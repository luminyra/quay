package gateway

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/luminyra/quay/internal/testbackend"
)

func TestDescriptorSetsShareAndReuse(t *testing.T) {
	data, err := proto.Marshal(testbackend.DescriptorSet())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "echo.binpb")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	d := newDescriptorSets()
	first, err := d.read(file)
	if err != nil {
		t.Fatal(err)
	}
	// Every route naming the file, and every refresh, gets the same registry.
	if again, err := d.read(file); err != nil || again != first {
		t.Fatalf("unchanged file parsed again: %v", err)
	}
	// A touched file with the same content keeps its registry.
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	if again, err := d.read(file); err != nil || again != first {
		t.Fatalf("same content parsed again: %v", err)
	}
	// New content is parsed.
	set := testbackend.DescriptorSet()
	set.File = append(set.File, &descriptorpb.FileDescriptorProto{Name: new("extra.proto")})
	changed, err := proto.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, later.Add(time.Minute), later.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if next, err := d.read(file); err != nil || next == first {
		t.Fatalf("changed file not parsed: %v", err)
	}
	// A broken file is an error, and a missing one too.
	if err := os.WriteFile(file, []byte("\xff\xff"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, later.Add(2*time.Minute), later.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.read(file); err == nil {
		t.Fatal("broken file accepted")
	}
	if _, err := d.read(filepath.Join(t.TempDir(), "missing.binpb")); err == nil {
		t.Fatal("missing file accepted")
	}
}

// A file written again within the timestamp granularity of its last read is
// read again, even when its size and modification time look unchanged.
func TestDescriptorSetsRereadRecentWrites(t *testing.T) {
	data, err := proto.Marshal(testbackend.DescriptorSet())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "echo.binpb")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now()
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	d := newDescriptorSets()
	first, err := d.read(file)
	if err != nil {
		t.Fatal(err)
	}
	// Same size and time, different content: still within racyWindow.
	broken := bytes.Repeat([]byte{0xff}, len(data))
	if err := os.WriteFile(file, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := d.read(file); err == nil {
		t.Fatal("a rewrite within the timestamp granularity was not read")
	}
	_ = first
}

func TestDescriptorSetsRetain(t *testing.T) {
	data, err := proto.Marshal(testbackend.DescriptorSet())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.binpb"), filepath.Join(dir, "b.binpb")
	for _, f := range []string{a, b} {
		if err := os.WriteFile(f, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := newDescriptorSets()
	for _, f := range []string{a, b} {
		if _, err := d.read(f); err != nil {
			t.Fatal(err)
		}
	}
	d.retain(map[string]bool{a: true})
	if _, ok := d.files[a]; !ok {
		t.Error("a used file was forgotten")
	}
	if _, ok := d.files[b]; ok {
		t.Error("an unused file was kept")
	}
}
