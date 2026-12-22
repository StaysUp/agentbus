// Command pricecheck reports where the built-in price table (cost/table.go)
// and a LiteLLM price file disagree. It is read-only: it prints the
// differences and never rewrites the table.
//
//	go run ./tools/pricecheck                  # fetch LiteLLM's current file
//	go run ./tools/pricecheck -file prices.json
//
// It prints one line per rate that differs and nothing when every shared
// rate matches. It exits 0 when nothing differs, 1 when something does and 2
// when the file cannot be read or the command line is wrong. See
// tools/pricecheck/README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/staysup/agentbus/cost"
)

// liteLLMURL is LiteLLM's price file on its main branch.
const liteLLMURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// maxPriceFile bounds a fetched price file. LiteLLM's is a few MiB.
var maxPriceFile int64 = 32 << 20

// fetchedLabel names a fetched file in errors: its temporary path is removed
// before the error is printed.
const fetchedLabel = "fetched price file"

// transport is the fetch client's round tripper; nil means
// http.DefaultTransport. Tests set it to reach a TLS test server.
var transport http.RoundTripper

var (
	errRedirectToHTTP  = errors.New("fetch price file: refused a redirect to http")
	errRedirectToHost  = errors.New("fetch price file: refused a redirect to another host")
	errTooManyRedirect = errors.New("fetch price file: too many redirects")
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pricecheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "read this LiteLLM price file instead of fetching one")
	url := fs.String("url", liteLLMURL, "fetch the LiteLLM price file from this URL")
	missing := fs.Bool("missing", false, "also list built-in models the file has no entry for")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	// A path given without -file would otherwise be ignored, and the live
	// file checked in its place.
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "pricecheck: unexpected argument %q; to read a price file, use -file %s\n", fs.Arg(0), fs.Arg(0))
		return 2
	}

	path, name := *file, *file
	if path == "" {
		name = fetchedLabel
		dir, err := os.MkdirTemp("", "pricecheck")
		if err != nil {
			fmt.Fprintln(stderr, "pricecheck: cannot create a temporary directory for the price file")
			return 2
		}
		defer os.RemoveAll(dir)
		path = filepath.Join(dir, "prices.json")
		if err := fetch(*url, path); err != nil {
			fmt.Fprintln(stderr, "pricecheck:", err)
			return 2
		}
	}
	theirs, err := cost.LoadLiteLLM(path)
	if err != nil {
		if errors.As(err, new(*os.PathError)) {
			fmt.Fprintf(stderr, "pricecheck: cannot read %s\n", name)
		} else {
			fmt.Fprintf(stderr, "pricecheck: %s is not a JSON price file\n", name)
		}
		return 2
	}
	// Valid JSON in another shape, such as {} or an error object, loads as an
	// empty table; comparing against it would report no drift.
	if len(theirs.Models()) == 0 {
		fmt.Fprintf(stderr, "pricecheck: %s has no model prices; is it a LiteLLM price file?\n", name)
		return 2
	}

	drift, absent := cost.Default().Diff(theirs)
	if len(drift) > 0 {
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "MODEL\tRATE\tBUILT-IN\tLITELLM")
		for _, d := range drift {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.Model, d.Rate, num(d.Have), num(d.Other))
		}
		if err := w.Flush(); err != nil {
			fmt.Fprintln(stderr, "pricecheck: cannot write the report")
			return 2
		}
	}
	if *missing {
		for _, m := range absent {
			fmt.Fprintf(stdout, "not in the file: %s\n", m)
		}
	}
	if len(drift) > 0 {
		return 1
	}
	return 0
}

// num prints a rate without the noise of scaling a per-token price to per
// million tokens (2.9999999999999996 prints as 3).
func num(f float64) string {
	return strconv.FormatFloat(f, 'g', 10, 64)
}

// fetch downloads the price file to path. Its errors are fixed wording, with
// at most the numeric HTTP status: Go's own error text, and the reason phrase
// a server sends, are never passed on.
func fetch(url, path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.New("fetch price file: -url is not a valid URL")
	}
	resp, err := newClient().Do(req)
	if err != nil {
		for _, refused := range []error{errRedirectToHTTP, errRedirectToHost, errTooManyRedirect} {
			if errors.Is(err, refused) {
				return refused
			}
		}
		return errors.New("fetch price file: the request failed or timed out")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch price file: HTTP status %d", resp.StatusCode)
	}
	f, err := os.Create(path)
	if err != nil {
		return errors.New("fetch price file: cannot write the temporary file")
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxPriceFile+1))
	if cerr := f.Close(); err == nil && cerr != nil {
		return errors.New("fetch price file: cannot write the temporary file")
	}
	if err != nil {
		return errors.New("fetch price file: the download was cut off")
	}
	if n > maxPriceFile {
		return fmt.Errorf("fetch price file: larger than %d bytes", maxPriceFile)
	}
	return nil
}

// newClient is the fetch's own client, not http.DefaultClient: it follows a
// redirect only to the same host and never to plain http, so a moved or
// tampered URL cannot send the request somewhere else.
func newClient() *http.Client {
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errTooManyRedirect
			}
			if req.URL.Host != via[0].URL.Host {
				return errRedirectToHost
			}
			if req.URL.Scheme == "http" {
				return errRedirectToHTTP
			}
			return nil
		},
	}
}
