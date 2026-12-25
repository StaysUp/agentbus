//go:build integration

package credentials

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/testwait"
)

// Codex P2, third round on the sender: a keyed call to a server that never
// finishes its TLS handshake ends with an error at the handshake limit,
// though nothing in the call's context would end it. The limit is the
// test's own (handshakeLimit); net/http's own timer ends the call, which no
// test clock reaches, so it runs in the integration suite only
// (TestSenderHandshakeHasALimit checks the limit without a wait).
func TestSenderHandshakeEndsAtItsLimit(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var held []net.Conn
	var mu sync.Mutex
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			c.Close()
		}
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c) // read nothing, answer nothing
			mu.Unlock()
		}
	}()
	was := handshakeLimit
	handshakeLimit = 50 * time.Millisecond
	t.Cleanup(func() { handshakeLimit = was })

	f, _ := files(t)
	n := name(t, "model/anthropic")
	if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	r, _ := http.NewRequest("GET", "https://"+host+"/v1/models", nil)
	var resp *http.Response
	done := make(chan error, 1)
	go func() {
		done <- f.Use(n, Call{Req: r, Host: host, Header: "X-Api-Key", Via: NewSender(SenderOptions{}), Reply: &resp})
	}()
	if err := testwait.Recv(t, "the call's end", done); err == nil || strings.Contains(err.Error(), marked) {
		t.Fatalf("the call to a server that never finishes its handshake: %v", err)
	}
}
