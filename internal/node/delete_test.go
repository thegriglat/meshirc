package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"testing"
	"time"
)

func TestDeleteBlocksAndFile(t *testing.T) {
	n := newTestNode(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, err := n.Blocks().Put(ctx, []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Blocks().Delete(ctx, c); err != nil {
		t.Fatal(err)
	}
	if ok, _ := n.Blocks().Has(ctx, c); ok {
		t.Fatal("block still stored")
	}
	if err := n.Blocks().Delete(ctx, c); err != nil {
		t.Fatalf("deleting an absent block: %v", err)
	}

	data := make([]byte, 3<<20) // several chunks: root + leaves
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	root, err := n.AddFile(ctx, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	k, err := n.DeleteFile(ctx, root)
	if err != nil || k < 2 {
		t.Fatalf("deleted %d blocks, %v", k, err)
	}
	if ok, _ := n.Blocks().Has(ctx, root); ok {
		t.Fatal("root still stored")
	}
	if k2, err := n.DeleteFile(ctx, root); err != nil || k2 != 0 {
		t.Fatalf("second delete: %d %v", k2, err)
	}
}
