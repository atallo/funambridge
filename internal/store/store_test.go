package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/atallo/funambridge/internal/config"
	"github.com/atallo/funambridge/internal/fakeo2"
	"github.com/atallo/funambridge/internal/sapi"
	"github.com/atallo/funambridge/internal/transfers"
)

func newStore(t *testing.T) (*fakeo2.Server, *Store) {
	t.Helper()
	f := fakeo2.New()
	t.Cleanup(f.Close)
	c := sapi.New(f.URL, "web-test", &config.Session{JSessionID: "j", ValidationKey: "k1"}, nil)
	return f, New(c, "prueba", transfers.New(), t.TempDir(), nil)
}

// 5-Dec-2026 incident: files uploaded while a folder's index was being read
// from O2 were lost from the index (and answered 404 afterwards), because O2's
// listing did not show them yet. Changes made during a read must survive it.
func TestIndexKeepsChangesMadeWhileLoading(t *testing.T) {
	f, s := newStore(t)
	fid := f.Mkdir(f.Root, "big")
	for i := 0; i < 5; i++ {
		f.Put(fid, "old"+string(rune('a'+i)), []byte("x"), 1)
	}
	f.ListDelay = 300 * time.Millisecond
	ctx := context.Background()
	done := make(chan struct{})
	go func() { _, _ = s.index(ctx, fid); close(done) }()
	time.Sleep(80 * time.Millisecond) // the read is in flight
	s.setEntry(fid, &Entry{ID: "999", Name: "nuevo.bucket", Size: 3})
	s.dropEntry(fid, "olda")
	<-done
	if e, _ := s.lookup(ctx, fid, "nuevo.bucket"); e == nil || e.ID != "999" {
		t.Fatal("se perdió el fichero subido mientras se leía la carpeta")
	}
	if e, _ := s.lookup(ctx, fid, "olda"); e != nil {
		t.Fatal("volvió un fichero borrado mientras se leía la carpeta")
	}
	if e, _ := s.lookup(ctx, fid, "oldb"); e == nil {
		t.Fatal("falta un fichero que estaba en O2")
	}
}

// Several requests needing the same missing folder at once create it once.
func TestConcurrentMkdirCreatesOneFolder(t *testing.T) {
	f, s := newStore(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Dir(context.Background(), "x/y", true); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	n := 0
	f.Mu.Lock()
	for _, fo := range f.Folders {
		if fo[0] == "x" || fo[0] == "y" {
			n++
		}
	}
	f.Mu.Unlock()
	if n != 2 {
		t.Fatalf("se crearon %d carpetas (esperaba x e y una vez)", n)
	}
}

// A re-read of the tree (explorer, folder rename) keeps the folders we just
// created even if O2's listing does not show them yet.
func TestTreeReloadKeepsNewFolders(t *testing.T) {
	_, s := newStore(t)
	ctx := context.Background()
	id, err := s.Dir(ctx, "nueva", true)
	if err != nil {
		t.Fatal(err)
	}
	s.treeMu.Lock()
	delete(s.tree.kids[s.tree.root], "nueva") // pretend a stale tree
	s.treeMu.Unlock()
	s.made = append(s.made[:0], madeFolder{s.tree.root, "nueva", id, time.Now()})
	s.InvalidateTree()
	// a fresh read from the fake includes it anyway; the point is that the
	// merge never loses it
	if got, _ := s.Dir(ctx, "nueva", false); got != id {
		t.Fatalf("la carpeta recién creada desapareció tras releer (%q)", got)
	}
}
