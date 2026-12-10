package model

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeBlock(t *testing.T) {
	got := NormalizeBlock("\n\r\na\tb\r\n  \x1b[31mred\x07  \n\u202eevil\n\xffok\n\n")
	want := []string{"a       b", "  [31mred", "evil", "ok"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if got := NormalizeBlock("ab\tc\td"); got[0] != "ab      c       d" {
		t.Fatalf("tab stops: %q", got[0])
	}
	if len(NormalizeBlock(" \n\t\n")) != 0 {
		t.Fatal("blank block has lines")
	}
}

func TestCheckClipBlock(t *testing.T) {
	if s, err := CheckBlock("x\r\ny\n"); err != nil || s != "x\ny" {
		t.Fatalf("CheckBlock = %q, %v", s, err)
	}
	if _, err := CheckBlock(" \n "); err == nil {
		t.Fatal("empty block accepted")
	}
	tall := strings.Repeat("l\n", MaxBlockLines+1)
	if _, err := CheckBlock(tall); err == nil || !strings.Contains(err.Error(), "41 lines") {
		t.Fatalf("tall: %v", err)
	}
	wide := "ok\n" + strings.Repeat("я", MaxBlockCols+1)
	if _, err := CheckBlock(wide); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("wide: %v", err)
	}
	if _, err := CheckBlock(strings.Repeat("я", MaxBlockCols)); err != nil {
		t.Fatalf("exactly %d columns: %v", MaxBlockCols, err)
	}
	c := ClipBlock(tall + wide)
	lines := strings.Split(c, "\n")
	if len(lines) != MaxBlockLines {
		t.Fatalf("clipped to %d lines", len(lines))
	}
	c = ClipBlock(wide)
	if l := strings.Split(c, "\n")[1]; len([]rune(l)) != MaxBlockCols {
		t.Fatalf("clipped width %d", len([]rune(l)))
	}
}
