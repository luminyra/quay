//go:build integration

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cratev1 "github.com/luminyra/crate/api/gen/go/crate/v1"
	crate "github.com/luminyra/crate/sdk/go"
	murmurv1 "github.com/luminyra/murmur/api/gen/go/murmur/v1"
	"github.com/luminyra/murmur/event"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// shelf is a crate in memory.
type shelf struct {
	mu    sync.Mutex
	files map[string]*cratev1.File
	away  bool
}

func (s *shelf) add(uploader, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := uploader + "/" + name
	s.files[key] = &cratev1.File{Key: key, Uploader: uploader, Purpose: postPurpose, ContentType: "image/png", Status: cratev1.FileStatus_FILE_STATUS_READY, CompleteTime: timestamppb.Now()}
	return key
}

func (s *shelf) has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[key] != nil
}

func (s *shelf) File(_ context.Context, key string) (*cratev1.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.files[key]; f != nil {
		return f, nil
	}
	if strings.Contains(key, ":") {
		return nil, status.Error(codes.InvalidArgument, "no key")
	}
	return nil, status.Error(codes.NotFound, "no file")
}

func (s *shelf) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.away {
		return status.Error(codes.Unavailable, "away")
	}
	delete(s.files, key)
	return nil
}

func (s *shelf) List(_ context.Context, o crate.ListOptions) iter.Seq2[*cratev1.File, error] {
	s.mu.Lock()
	files := slices.Collect(maps.Values(s.files))
	s.mu.Unlock()
	return func(yield func(*cratev1.File, error) bool) {
		for _, f := range files {
			if f.Purpose == o.Purpose && !yield(f, nil) {
				return
			}
		}
	}
}

// board is a murmur in memory. made is called with a post before the answer
// goes out, and what it returns is answered instead.
type board struct {
	murmurv1.FeedServiceClient
	mu    sync.Mutex
	posts map[string]*murmurv1.Post // by author and request
	count int
	made  func(*murmurv1.Post) error
}

// delete deletes a post, of which murmur tells then.
func (b *board) delete(post *murmurv1.Post) event.Message[event.PostData] {
	b.mu.Lock()
	defer b.mu.Unlock()
	maps.DeleteFunc(b.posts, func(_ string, p *murmurv1.Post) bool { return p.GetId() == post.GetId() })
	return told(post)
}

func author(ctx context.Context) string {
	md, _ := metadata.FromOutgoingContext(ctx)
	return strings.Join(md.Get("murmur-user-id"), "")
}

func (b *board) CreatePost(ctx context.Context, in *murmurv1.CreatePostRequest, _ ...grpc.CallOption) (*murmurv1.CreatePostResponse, error) {
	b.mu.Lock()
	id := author(ctx) + ":" + in.GetRequestId()
	p, again := b.posts[id]
	if !again {
		b.count++
		p = &murmurv1.Post{Id: fmt.Sprintf("pst_%d", b.count), Author: author(ctx), Content: in.GetContent()}
		b.posts[id] = p
	}
	b.mu.Unlock()
	if b.made != nil {
		if err := b.made(p); err != nil {
			return nil, err
		}
	}
	return &murmurv1.CreatePostResponse{Post: p, Duplicate: again}, nil
}

// ListPosts has one post to a page.
func (b *board) ListPosts(ctx context.Context, in *murmurv1.ListPostsRequest, _ ...grpc.CallOption) (*murmurv1.ListPostsResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if in.GetAuthor() != author(ctx) {
		return nil, errors.New("not asked in the author's place")
	}
	var ids []string
	for _, p := range b.posts {
		if p.GetAuthor() == in.GetAuthor() && p.GetId() > in.GetPageToken() {
			ids = append(ids, p.GetId())
		}
	}
	slices.Sort(ids)
	out := &murmurv1.ListPostsResponse{}
	for _, p := range b.posts {
		if len(ids) > 0 && p.GetId() == ids[0] {
			out.Posts = []*murmurv1.Post{p}
		}
	}
	if len(ids) > 1 {
		out.NextPageToken = ids[0]
	}
	return out, nil
}

func told(p *murmurv1.Post) event.Message[event.PostData] {
	m := event.Message[event.PostData]{Data: event.PostData{PostID: p.GetId(), AuthorID: p.GetAuthor()}}
	for _, a := range p.GetContent().GetAttachments() {
		m.Data.Attachments = append(m.Data.Attachments, event.Attachment{Key: a.GetKey(), ContentType: a.GetContentType()})
	}
	return m
}

func newPosts(t *testing.T) (*posts, *shelf, *board) {
	t.Helper()
	base := os.Getenv("QUAY_TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("QUAY_TEST_DATABASE_URL is not set: run make integration")
	}
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("scribe_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
		db.Close()
	})
	if _, err := db.ExecContext(t.Context(), postSchema); err != nil {
		t.Fatal(err)
	}
	s, b := &shelf{files: map[string]*cratev1.File{}}, &board{posts: map[string]*murmurv1.Post{}}
	return &posts{db: db, files: s, feed: b}, s, b
}

func (p *posts) must(t *testing.T, request string, files ...string) *murmurv1.Post {
	t.Helper()
	post, err := p.publish(t.Context(), "ann", request, "hello", files)
	if err != nil {
		t.Fatalf("%s: %v", request, err)
	}
	return post
}

func (p *posts) expire(t *testing.T) {
	t.Helper()
	if _, err := p.db.ExecContext(t.Context(), `UPDATE post_files SET until = now() - interval '1 second' WHERE until IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
}

func holders(t *testing.T, p *posts) (n int) {
	t.Helper()
	if err := p.db.QueryRowContext(t.Context(), `SELECT count(*) FROM post_files`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPublishChecksFiles(t *testing.T) {
	p, s, b := newPosts(t)
	good := s.add("ann", "good")
	pending, avatar := s.add("ann", "pending"), s.add("ann", "avatar")
	s.files[pending].Status = cratev1.FileStatus_FILE_STATUS_PENDING
	s.files[avatar].Purpose = "avatar"
	for _, bad := range []string{"ann/none", s.add("bo", "his"), pending, avatar} {
		if _, err := p.publish(t.Context(), "ann", "r", "hello", []string{good, bad}); !errors.Is(err, errNoFile) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if n := holders(t, p); len(b.posts) != 0 || n != 0 {
		t.Errorf("%d posts, %d holders", len(b.posts), n)
	}
	post := p.must(t, "r", good)
	if a := post.GetContent().GetAttachments(); len(a) != 1 || a[0].GetKey() != good || a[0].GetContentType() != "image/png" {
		t.Errorf("attachments %v", a)
	}
}

// A file goes with the last post that has it, and a changed post, which is
// another one, keeps what it still has.
func TestSharedFiles(t *testing.T) {
	p, s, b := newPosts(t)
	kept, dropped, added := s.add("ann", "kept"), s.add("ann", "dropped"), s.add("ann", "added")
	first := p.must(t, "first", kept, dropped)
	second := p.must(t, "second", kept, added)
	for range 2 { // the event comes twice
		if err := p.deleted(t.Context(), b.delete(first)); err != nil {
			t.Fatal(err)
		}
	}
	if !s.has(kept) || s.has(dropped) || !s.has(added) {
		t.Errorf("after the first: %v", s.files)
	}
	// Late word of its making does not bring it back.
	if err := errors.Join(p.created(t.Context(), told(first)), p.deleted(t.Context(), b.delete(second))); err != nil {
		t.Fatal(err)
	}
	if n := holders(t, p); len(s.files) != 0 || n != 0 {
		t.Errorf("after both: %v, %d holders", s.files, n)
	}
}

func TestRequestAgain(t *testing.T) {
	p, s, _ := newPosts(t)
	a, b := s.add("ann", "a"), s.add("ann", "b")
	post := p.must(t, "r", a)
	if again := p.must(t, "r", b); again.GetId() != post.GetId() { // with another file, which it does not get
		t.Errorf("a second post: %v", again)
	}
	if n := holders(t, p); n != 1 {
		t.Errorf("%d holders", n)
	}
}

// A post may be deleted before the app has seen that it was made.
func TestDeletedAtOnce(t *testing.T) {
	p, s, b := newPosts(t)
	b.made = func(post *murmurv1.Post) error { return p.deleted(t.Context(), b.delete(post)) }
	p.must(t, "r", s.add("ann", "a"))
	if n := holders(t, p); len(s.files) != 0 || n != 0 {
		t.Errorf("%v, %d holders", s.files, n)
	}
}

// murmur made the post, and its answer was lost.
func TestLostAnswer(t *testing.T) {
	for _, how := range []string{"sent again", "told of", "neither"} {
		p, s, b := newPosts(t)
		file := s.add("ann", "a")
		b.made = func(*murmurv1.Post) error { return status.Error(codes.Unavailable, "lost") }
		if _, err := p.publish(t.Context(), "ann", "r", "hello", []string{file}); status.Code(err) != codes.Unavailable {
			t.Fatal(err)
		}
		b.made = nil
		post := b.posts["ann:r"]
		switch how {
		case "sent again":
			p.must(t, "r", file)
		case "told of":
			if err := p.created(t.Context(), told(post)); err != nil {
				t.Fatal(err)
			}
		}
		p.expire(t)
		s.files[file].CompleteTime = timestamppb.New(time.Now().Add(-2 * unusedFor))
		if err := p.sweep(t.Context()); err != nil || !s.has(file) {
			t.Errorf("%s: the post lost its file: %v", how, err)
		}
		if err := p.deleted(t.Context(), b.delete(post)); err != nil || s.has(file) || holders(t, p) != 0 {
			t.Errorf("%s: the file stays: %v", how, err)
		}
	}
}

func TestCrateAway(t *testing.T) {
	p, s, b := newPosts(t)
	file := s.add("ann", "a")
	post := p.must(t, "r", file)
	s.away = true
	if err := p.deleted(t.Context(), b.delete(post)); err == nil || holders(t, p) != 1 {
		t.Errorf("handled without crate: %v", err)
	}
	s.away = false
	if err := p.deleted(t.Context(), b.delete(post)); err != nil || s.has(file) {
		t.Errorf("again: %v", err)
	}
}

// A post that another backend made may have any file. Those that are not for
// posts stay when it is deleted, and so do addresses that crate does not know.
func TestForeignPost(t *testing.T) {
	p, s, b := newPosts(t)
	banner, avatar := s.add("backend", "banner"), s.add("bo", "avatar")
	s.files[banner].Purpose, s.files[avatar].Purpose = "banner", "avatar"
	post := &murmurv1.Post{Id: "pst_x", Author: "official", Content: &murmurv1.PostContent{
		Attachments: []*murmurv1.Attachment{{Key: banner}, {Key: avatar}, {Key: "https://example.test/a.png"}},
	}}
	if err := errors.Join(p.created(t.Context(), told(post)), p.deleted(t.Context(), b.delete(post))); err != nil {
		t.Fatal(err)
	}
	if !s.has(banner) || !s.has(avatar) {
		t.Errorf("left: %v", s.files)
	}
}

// The app does not know that a second post has the file, since its database is
// a backup from before it, or murmur's answer was lost and its word is late.
// The first post's end leaves the file, and the second's takes it.
func TestUnknownPost(t *testing.T) {
	for _, how := range []string{"restored", "answer lost"} {
		p, s, b := newPosts(t)
		file := s.add("ann", "a")
		first := p.must(t, "first", file)
		if how == "restored" {
			second := p.must(t, "second", file)
			if _, err := p.db.ExecContext(t.Context(), `DELETE FROM post_files WHERE holder = 'post:' || $1::text`, second.GetId()); err != nil {
				t.Fatal(err)
			}
		} else {
			b.made = func(*murmurv1.Post) error { return status.Error(codes.Unavailable, "lost") }
			if _, err := p.publish(t.Context(), "ann", "second", "hello", []string{file}); status.Code(err) != codes.Unavailable {
				t.Fatal(err)
			}
			p.expire(t)
		}
		if err := p.deleted(t.Context(), b.delete(first)); err != nil || !s.has(file) {
			t.Errorf("%s: the second post lost its file: %v", how, err)
		}
		if err := p.deleted(t.Context(), b.delete(b.posts["ann:second"])); err != nil || s.has(file) {
			t.Errorf("%s: the file stays: %v", how, err)
		}
	}
}

func TestSweep(t *testing.T) {
	p, s, _ := newPosts(t)
	unused, fresh, one, two := s.add("ann", "unused"), s.add("ann", "fresh"), s.add("ann", "one"), s.add("ann", "two")
	p.must(t, "one", one)
	p.must(t, "two", two)
	for key, f := range s.files {
		if key != fresh {
			f.CompleteTime = timestamppb.New(time.Now().Add(-2 * unusedFor))
		}
	}
	// A backup from before the posts knows nothing of them.
	if _, err := p.db.ExecContext(t.Context(), `DELETE FROM post_files`); err != nil {
		t.Fatal(err)
	}
	if err := p.sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.has(unused) || !s.has(fresh) || !s.has(one) || !s.has(two) {
		t.Errorf("left: %v", s.files)
	}
	if n := holders(t, p); n != 2 {
		t.Errorf("%d holders", n)
	}
}

// Whatever comes first of the end of one post and the making of the next, the
// next has its file or is refused.
func TestRace(t *testing.T) {
	p, s, b := newPosts(t)
	refused := 0
	for i := range 60 {
		file, other := s.add("ann", fmt.Sprint("a", i)), s.add("ann", fmt.Sprint("b", i))
		post := p.must(t, fmt.Sprint("first", i), file, other)
		var wg sync.WaitGroup
		var err1, err2 error
		wg.Go(func() { err1 = p.deleted(t.Context(), b.delete(post)) })
		wg.Go(func() {
			_, err2 = p.publish(t.Context(), "ann", fmt.Sprint("next", i), "hello", []string{other, file})
		})
		wg.Wait()
		if errors.Is(err2, errNoFile) {
			refused++
			err2 = nil
		} else if !s.has(file) || !s.has(other) {
			t.Errorf("round %d: a post without its files", i)
		}
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d of 60 were refused", refused)
}
