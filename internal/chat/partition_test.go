package chat

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

// TestPartitionHeal: two islands of two clients each write to the same
// channel concurrently without any connection between the islands. After
// a single link joins them, every client must end up with the same set of
// messages in the same order (as History returns them).
func TestPartitionHeal(t *testing.T) {
	const (
		channel = "#split"
		secret  = "j7Hq0cY0x6s1m2Xn9pQ4rA"
		perNode = 4
	)
	a1, a2 := newTC(t, "a1", ""), newTC(t, "a2", "")
	b1, b2 := newTC(t, "b1", ""), newTC(t, "b2", "")
	islands := [][]*tc{{a1, a2}, {b1, b2}}
	all := []*tc{a1, a2, b1, b2}

	connect(t, a2, a1)
	connect(t, b2, b1)
	for _, x := range all {
		if err := x.Join(ctx(t), channel, secret); err != nil {
			t.Fatal(err)
		}
	}
	for _, isl := range islands {
		for _, x := range isl {
			x.waitPeers(channel, 1)
		}
	}

	// Everyone writes concurrently, interleaving with the island peer.
	var texts []string
	var wg sync.WaitGroup
	errs := make(chan error, len(all)*perNode)
	for _, x := range all {
		for i := range perNode {
			texts = append(texts, fmt.Sprintf("%s-%d", x.name, i))
		}
		wg.Add(1)
		go func(x *tc) {
			defer wg.Done()
			for i := range perNode {
				if err := x.Send(ctx(t), channel, model.KindText, fmt.Sprintf("%s-%d", x.name, i)); err != nil {
					errs <- fmt.Errorf("%s: %w", x.name, err)
					return
				}
			}
		}(x)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Each island converges internally and sees nothing from the other.
	for _, isl := range islands {
		for _, x := range isl {
			for _, y := range isl {
				for i := range perNode {
					x.waitMsg(channel, fmt.Sprintf("%s-%d", y.name, i))
				}
			}
		}
	}
	for _, x := range all {
		other := "b"
		if strings.HasPrefix(x.name, "b") {
			other = "a"
		}
		if x.has(func(ev Event) bool {
			return ev.Type == EvMessage && ev.Buffer == channel && strings.HasPrefix(ev.Msg.Text, other)
		}) {
			t.Fatalf("%s saw a message from the other island before the merge:\n%s", x.name, x.dump())
		}
	}

	// Heal the partition with one link; heads sync must merge the logs.
	connect(t, b1, a1)
	for _, x := range all {
		for _, text := range texts {
			x.waitMsg(channel, text)
		}
	}
	// A message after the merge is causally after everything and reaches all.
	send(t, b2, channel, "after merge")
	texts = append(texts, "after merge")
	for _, x := range all {
		x.waitMsg(channel, "after merge")
	}

	want := waitHistory(t, a1, channel, len(texts))
	gotTexts := make([]string, len(want))
	for i, m := range want {
		gotTexts[i] = m.Text
	}
	sort.Strings(gotTexts)
	sortedTexts := append([]string(nil), texts...)
	sort.Strings(sortedTexts)
	if strings.Join(gotTexts, "\n") != strings.Join(sortedTexts, "\n") {
		t.Fatalf("a1 history set:\n%v\nwant:\n%v", gotTexts, sortedTexts)
	}
	ids := func(ms []messageView) string {
		var b strings.Builder
		for _, m := range ms {
			fmt.Fprintf(&b, "%s %q\n", m.ID, m.Text)
		}
		return b.String()
	}
	ref := ids(want)
	for _, x := range all[1:] {
		got := waitHistory(t, x, channel, len(texts))
		if s := ids(got); s != ref {
			t.Fatalf("history order differs:\n%s:\n%s\n%s:\n%s", a1.name, ref, x.name, s)
		}
	}
	// The post-merge message is last by both clock and timestamp.
	if last := want[len(want)-1]; last.Text != "after merge" {
		t.Fatalf("last message is %q, want %q", last.Text, "after merge")
	}
}

type messageView struct{ ID, Text string }

// waitHistory polls History until it holds n messages (AddMessage may lag
// slightly behind the EvMessage event).
func waitHistory(t *testing.T, x *tc, buffer string, n int) []messageView {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		h, err := x.History(buffer, 1000, model.Cursor{})
		if err != nil {
			t.Fatalf("%s: history: %v", x.name, err)
		}
		if len(h) >= n {
			if len(h) > n {
				t.Fatalf("%s: history has %d messages, want %d", x.name, len(h), n)
			}
			out := make([]messageView, len(h))
			for i, m := range h {
				out[i] = messageView{m.ID, m.Text}
			}
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: history has %d of %d messages", x.name, len(h), n)
		}
		time.Sleep(50 * time.Millisecond) // poll interval, not a fixed wait
	}
}
