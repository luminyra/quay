package gateway

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// descriptorSets reads descriptor set files once for all transcode routes.
// Routes that name the same file share one registry, and a refresh of an
// unchanged file returns the registry it already has: parsing a set costs
// megabytes, and every route refreshes every minute.
type descriptorSets struct {
	mu    sync.Mutex
	files map[string]*descriptorSet
}

type descriptorSet struct {
	size    int64
	modTime time.Time
	// readAt is when the file was last read. A modification time this close
	// to it may hide a later write within the file system's timestamp
	// granularity, so such a file is read again.
	readAt time.Time
	sum    [sha256.Size]byte
	files  *protoregistry.Files
}

// racyWindow covers coarse file system timestamps, such as one or two
// seconds on some network and FAT file systems.
const racyWindow = 2 * time.Second

func newDescriptorSets() *descriptorSets {
	return &descriptorSets{files: map[string]*descriptorSet{}}
}

// read returns the registry of file. A file whose size and modification time
// are unchanged, and older than the last read by more than racyWindow, is not
// read again; one whose content is unchanged is not parsed again.
func (d *descriptorSets) read(file string) (*protoregistry.Files, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	cached := d.files[file]
	if cached != nil && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) &&
		cached.readAt.Sub(info.ModTime()) > racyWindow {
		return cached.files, nil
	}
	readAt := time.Now()
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if cached != nil && bytes.Equal(cached.sum[:], sum[:]) {
		cached.size, cached.modTime, cached.readAt = info.Size(), info.ModTime(), readAt
		return cached.files, nil
	}
	files, err := parseDescriptorSet(file, data)
	if err != nil {
		return nil, err
	}
	d.files[file] = &descriptorSet{size: info.Size(), modTime: info.ModTime(), readAt: readAt, sum: sum, files: files}
	return files, nil
}

// retain forgets the files that no route names any more.
func (d *descriptorSets) retain(used map[string]bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for file := range d.files {
		if !used[file] {
			delete(d.files, file)
		}
	}
}

func parseDescriptorSet(file string, data []byte) (*protoregistry.Files, error) {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return files, nil
}
