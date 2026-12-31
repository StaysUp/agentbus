package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/store"
)

// check reads both records whole, from the files, and fails at the first
// difference. The new one is read by the readers agentbus has (store).
func (u *upgrade) check(path, part string) error {
	if err := u.step("check"); err != nil {
		return err
	}
	if err := store.CheckShape(part); err != nil {
		return err
	}
	old, err := openFile(path)
	if err != nil {
		return err
	}
	defer old.Close()
	nw, err := openFile(part)
	if err != nil {
		return err
	}
	defer nw.Close()
	p, err := planOf(old)
	if err != nil {
		return err
	}
	var sound string
	if err := nw.QueryRow(`PRAGMA integrity_check(1)`).Scan(&sound); err != nil {
		return err
	}
	if sound != "ok" {
		return fmt.Errorf("SQLite finds the new record not sound: %s", sound)
	}
	c := &checker{u: u, plan: p, old: old, nw: nw}
	for _, f := range []func() error{c.schema, c.events, c.pieces, c.calls, c.replies, c.runs, func() error { return c.copies(path, part) }} {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

type checker struct {
	u       *upgrade
	plan    plan
	old, nw *sql.DB
	rows    int
	// added are the pieces of whole tops cut here, which the old record has not.
	added map[string]bool
	// named are the runs the calls name.
	named map[[sha256.Size]byte]bool
}

func (c *checker) row() error {
	if c.rows++; c.rows%roomRows == 0 {
		return c.u.step("check row")
	}
	return nil
}

func (c *checker) schema() error {
	got, err := store.SchemaOf(c.nw, "main")
	if err != nil {
		return err
	}
	if !slices.Equal(got, c.plan.objects) {
		return errors.New("the new record has not the tables and indexes it should")
	}
	return nil
}

// pairs walks two reads side by side: row is told of each pair, with false for
// one that has ended.
func pairs(a, b *sql.Rows, row func(x, y bool) error) error {
	defer a.Close()
	defer b.Close()
	for {
		x, y := a.Next(), b.Next()
		if !x && !y {
			return errors.Join(a.Err(), b.Err())
		}
		if err := errors.Join(a.Err(), b.Err()); err != nil {
			return err
		}
		if err := row(x, y); err != nil {
			return err
		}
	}
}

func (c *checker) both(oldQ, newQ string, row func(o, n *sql.Rows, x, y bool) error) error {
	o, err := c.old.Query(oldQ)
	if err != nil {
		return err
	}
	n, err := c.nw.Query(newQ)
	if err != nil {
		o.Close()
		return err
	}
	return pairs(o, n, func(x, y bool) error {
		if err := c.row(); err != nil {
			return err
		}
		return row(o, n, x, y)
	})
}

func (c *checker) events() error {
	const cols = `SELECT seq, session, turn, kind, time, client, data`
	return c.both(cols+` FROM events ORDER BY seq`, cols+`, beside FROM events ORDER BY seq`, func(o, n *sql.Rows, x, y bool) error {
		if !x || !y {
			return errors.New("the new record has not as many events")
		}
		var a, b eventRow
		var beside []byte
		if err := errors.Join(a.scan(o), b.scan(n, &beside)); err != nil {
			return err
		}
		whole, err := store.UnpackEvent(b.data, beside)
		if err != nil {
			return fmt.Errorf("event %d: %w", a.seq, err)
		}
		if b.data = string(whole); a != b {
			return fmt.Errorf("event %d is not the same in the new record", a.seq)
		}
		return nil
	})
}

// pieces checks the old pieces, which are the first of the new ones, in their
// order. What follows are the pieces of tops cut here (calls).
func (c *checker) pieces() error {
	c.added = map[string]bool{}
	return c.both(`SELECT hash, bytes, size, created FROM pieces ORDER BY rowid`, `SELECT hash, held, size, bytes, created FROM pieces ORDER BY rowid`,
		func(o, n *sql.Rows, x, y bool) error {
			if !y {
				return errors.New("the new record has not as many pieces")
			}
			var hash string
			var kept []byte
			var held int
			var size, created int64
			if err := n.Scan(&hash, &held, &size, &kept, &created); err != nil {
				return err
			}
			raw, err := store.UnpackBytes(held, size, kept)
			if err != nil {
				return fmt.Errorf("piece %s: %w", hash, err)
			}
			if !x {
				if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != hash {
					return fmt.Errorf("piece %s has not the bytes its hash names", hash)
				}
				c.added[hash] = true
				return nil
			}
			var was string
			var bytesWas []byte
			var sizeWas, createdWas int64
			if err := o.Scan(&was, &bytesWas, &sizeWas, &createdWas); err != nil {
				return err
			}
			if was != hash || sizeWas != size || createdWas != created || !bytes.Equal(raw, bytesWas) {
				return fmt.Errorf("piece %s is not the same in the new record", was)
			}
			return nil
		})
}

// calls checks each call's fields, its list entry by entry, and its top: the
// entries of one that was in pieces, and the joined bytes of one that was whole.
func (c *checker) calls() error {
	c.named = map[[sha256.Size]byte]bool{}
	reader := store.NewCallReader(c.nw)
	used := map[string]bool{}
	name := func(list []byte) {
		for ; len(list) >= sha256.Size; list = list[sha256.Size:] {
			c.named[[sha256.Size]byte(list)] = true
		}
	}
	err := c.both(oldCalls, `SELECT exchange, session, vendor, time, size, top, top_list, list FROM calls ORDER BY rowid`, func(o, n *sql.Rows, x, y bool) error {
		if !x || !y {
			return errors.New("the new record has not as many calls")
		}
		var a, b callRow
		var top, topList, list []byte
		if err := errors.Join(a.scan(o), n.Scan(&b.exchange, &b.session, &b.vendor, &b.time, &b.size, &top, &topList, &list)); err != nil {
			return err
		}
		fail := func(what string) error { return fmt.Errorf("call %s: %s in the new record", a.exchange, what) }
		if a.exchange != b.exchange || a.session != b.session || a.vendor != b.vendor || a.time != b.time || a.size != b.size {
			return fail("its fields are not the same")
		}
		got, err := reader.Read(top, topList, list)
		if err != nil {
			return fmt.Errorf("call %s: %w", a.exchange, err)
		}
		want, _, err := a.parts()
		if err != nil {
			return err
		}
		if !slices.Equal(got.Pieces, want.Pieces) {
			return fail("its list of pieces is not the same")
		}
		// The hashes after each list's count, which ends where they begin.
		name(top)
		name(topList[len(topList)%sha256.Size:])
		name(list[len(list)%sha256.Size:])
		if a.topPieces != nil {
			if string(got.Skeleton) != a.top || !slices.Equal(got.Top, want.Top) {
				return fail("its top is not the same")
			}
			return nil
		}
		at, ps := make([]int, len(got.Top)), make([][]byte, len(got.Top))
		for i, t := range got.Top {
			used[t.Hash] = true
			at[i] = t.At
			if ps[i], err = c.newPiece(t.Hash); err != nil {
				return fmt.Errorf("call %s: %w", a.exchange, err)
			}
		}
		if whole, err := body.JoinTop(got.Skeleton, at, ps); err != nil || string(whole) != a.top {
			return fail("its top is not the same")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for h := range c.added {
		if !used[h] {
			return fmt.Errorf("the new record has a piece %s that neither the old one nor a call has", h)
		}
	}
	return nil
}

func (c *checker) newPiece(hash string) ([]byte, error) {
	var held int
	var size int64
	var kept []byte
	if err := c.nw.QueryRow(`SELECT held, size, bytes FROM pieces WHERE hash = ?`, hash).Scan(&held, &size, &kept); err != nil {
		return nil, fmt.Errorf("piece %s: %w", hash, err)
	}
	return store.UnpackBytes(held, size, kept)
}

// runs checks that the lists' table holds what the calls name and no more.
func (c *checker) runs() error {
	return each(c.nw, func(r *sql.Rows) error {
		var hash []byte
		if err := r.Scan(&hash); err != nil {
			return err
		}
		if len(hash) != sha256.Size || !c.named[[sha256.Size]byte(hash)] {
			return errors.New("the new record has a list no call names")
		}
		return nil
	}, `SELECT hash FROM call_runs`)
}

// replies are checked here row by row, as their order is what the search reads.
func (c *checker) replies() error {
	const q = `SELECT exchange, hash, status, stop, time FROM replies ORDER BY rowid`
	return c.both(q, q, func(o, n *sql.Rows, x, y bool) error {
		if !x || !y {
			return errors.New("the new record has not as many replies")
		}
		type reply struct {
			exchange, hash, stop string
			status, time         int64
		}
		var a, b reply
		if err := errors.Join(o.Scan(&a.exchange, &a.hash, &a.status, &a.stop, &a.time), n.Scan(&b.exchange, &b.hash, &b.status, &b.stop, &b.time)); err != nil {
			return err
		}
		if a != b {
			return fmt.Errorf("the reply of call %s is not the same in the new record", a.exchange)
		}
		return nil
	})
}

// copies checks the tables that are as they were: the same rows, by count and
// by neither holding one the other lacks.
func (c *checker) copies(path, part string) error {
	db, err := openFile(part)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`ATTACH DATABASE ? AS old`, uri(path, "mode=ro", "immutable=1")); err != nil {
		return err
	}
	tables := c.plan.copied
	if c.plan.counter {
		tables = append(slices.Clone(tables), copied{"sqlite_sequence", "name, seq"})
	}
	for _, cp := range tables {
		t := cp.table
		if err := c.u.step("check " + t); err != nil {
			return err
		}
		o, n := `SELECT `+cp.columns+` FROM old.`+quote(t), `SELECT `+cp.columns+` FROM main.`+quote(t)
		if t == "meta" {
			o += ` WHERE key NOT IN (` + indexMarks + `)`
		}
		var differ int64
		if err := db.QueryRow(`SELECT abs((SELECT COUNT(*) FROM (` + o + `)) - (SELECT COUNT(*) FROM (` + n + `)))
			+ (SELECT COUNT(*) FROM (` + o + ` EXCEPT ` + n + `)) + (SELECT COUNT(*) FROM (` + n + ` EXCEPT ` + o + `))`).Scan(&differ); err != nil {
			return fmt.Errorf("compare table %s: %w", t, err)
		}
		if differ != 0 {
			return fmt.Errorf("table %s is not the same in the new record", t)
		}
	}
	for _, e := range c.plan.extra {
		t, col, key := quote(e.table), quote(e.column), rowKey[e.table]
		var differ int64
		if err := db.QueryRow(`SELECT COUNT(*) FROM old.` + t + ` o LEFT JOIN main.` + t + ` n ON n.` + key + ` = o.` + key + ` WHERE o.` + col + ` IS NOT n.` + col).Scan(&differ); err != nil {
			return fmt.Errorf("compare the column %s of %s: %w", e.column, e.table, err)
		}
		if differ != 0 {
			return fmt.Errorf("the column %s of %s is not the same in the new record", e.column, e.table)
		}
	}
	return nil
}
