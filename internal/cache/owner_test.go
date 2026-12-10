package cache

import (
	"path/filepath"
	"testing"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

func TestCacheCarriesOwner(t *testing.T) {
	dir := t.TempDir()
	l, _ := ledger.Open(dir)
	c, err := Open(filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l.Append("a", item.KindCreated, "me", item.Fields{Kind: ptr("story"), Title: ptr("A"), Owner: ptr("ada@example.com")})
	l.Append("b", item.KindCreated, "me", item.Fields{Kind: ptr("story"), Title: ptr("B")})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	l.Append("a", item.KindOwnerChanged, "me", item.OwnerChange{From: "ada@example.com", To: "bob@example.com", By: "ada@example.com"})
	if err := c.Sync(l); err != nil {
		t.Fatal(err)
	}
	items, err := c.Items(Query{})
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{}
	for _, it := range items {
		owners[it.ID] = it.Owner
	}
	if owners["a"] != "bob@example.com" || owners["b"] != "" || len(owners) != 2 {
		t.Fatalf("owners in the cache: %v", owners)
	}
	var version int
	if err := c.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 9 {
		t.Fatalf("schema version %d, %v", version, err)
	}
}
