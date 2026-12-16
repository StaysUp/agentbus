//go:build integration

package gateway

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// The timeout's wakeup must not be lost when it fires before Settle waits.
// Many short timeouts on a turn that never settles must each return false
// promptly.
func TestSettleTimeoutWakeupIsNeverLost(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:1")
	g := New(u, anthropic.Adapter{}, &event.Memory{})
	t.Cleanup(g.Close)
	g.track(&exchange{}, "s1", "t_stuck") // never released
	for i := 0; i < 3000; i++ {
		done := make(chan bool, 1)
		timeout := time.Duration(i%50) * time.Microsecond
		go func() { done <- g.Settle("s1", "t_stuck", timeout) }()
		if testwait.Recv(t, fmt.Sprintf("Settle with timeout %v to return: a lost wakeup waits here", timeout), done) {
			t.Fatal("settled a turn with an open call")
		}
	}
}
