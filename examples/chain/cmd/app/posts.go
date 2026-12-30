package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"slices"
	"time"

	cratev1 "github.com/luminyra/crate/api/gen/go/crate/v1"
	crate "github.com/luminyra/crate/sdk/go"
	murmurv1 "github.com/luminyra/murmur/api/gen/go/murmur/v1"
	"github.com/luminyra/murmur/event"
	murmur "github.com/luminyra/murmur/sdk/go"
	ward "github.com/luminyra/ward/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Posts with files. crate has the files and murmur the posts, and neither
// knows of the other: murmur takes any key, and crate keeps a file until it
// is told to delete it. The app is between them. It makes the posts, for its
// signed-in users, so that no post has a file that is missing or another's,
// and it keeps which posts have which file, so that a file goes with the last
// of them.
//
// Everything else goes past the app: users upload to crate, and read, delete
// and comment on posts at murmur, both through quay. The app hears of what
// was deleted there from murmur's events, whoever deleted it.
//
// A file deleted by mistake is gone, and one kept by mistake only takes room.
// So the app's own table is enough to keep a file, and never to delete one:
// before that, crate is to say that the file is for posts, and murmur that
// none of its uploader's posts has it.

// postSchema is what the app keeps. A file is in use by its holders: posts
// that have it, and requests that are making one, which hold it for a while.
const postSchema = `
CREATE TABLE IF NOT EXISTS post_files (
	file   text NOT NULL,
	holder text NOT NULL, -- post:<ID> or request:<user>:<ID>
	until  timestamptz,   -- of a request
	PRIMARY KEY (file, holder)
);
CREATE INDEX IF NOT EXISTS post_files_holder ON post_files (holder);
-- The posts deleted lately, for word of their making that comes late.
CREATE TABLE IF NOT EXISTS deleted_posts (
	post text PRIMARY KEY,
	at   timestamptz NOT NULL DEFAULT now()
);`

const (
	// postPurpose is what the files of posts are uploaded for, in crate's
	// configuration. They are this app's to delete: a backend that posts by
	// itself needs a purpose of its own for its files.
	postPurpose = "post"
	// postTimeout bounds the making of a post, and the work on an event.
	postTimeout = 15 * time.Second
	// unusedFor is how long a file may be in no post before it is deleted:
	// the time to finish writing one. It is short for the checks to see its
	// end; give people a day. It must be longer than postTimeout.
	unusedFor = 20 * time.Second
	// deletedFor is how long a deleted post is known: longer than an event
	// may take to arrive, for which murmur's stream keeps it.
	deletedFor = 30 * 24 * time.Hour
)

// errNoFile is that of a file that is missing, not uploaded to its end, for
// something else, or another user's. The app does not say which: whether
// others have a file is not for the caller to know.
var errNoFile = errors.New("no such file of the user's")

// fileStore is what the app asks of crate; *crate.Client is one.
type fileStore interface {
	File(ctx context.Context, key string) (*cratev1.File, error)
	List(ctx context.Context, o crate.ListOptions) iter.Seq2[*cratev1.File, error]
	Delete(ctx context.Context, key string) error
}

type posts struct {
	db    *sql.DB
	files fileStore
	feed  murmurv1.FeedServiceClient
}

// with runs do in a transaction that has the files to itself. Whoever finds
// a file unused and deletes it, and whoever is about to use it, do so one
// after the other. The locks last while crate and murmur are asked, which is
// what they are for, and so does a connection to the database: calls need a
// deadline, and a pool with a limit needs room for the app's other queries.
func (p *posts) with(ctx context.Context, files []string, do func(*sql.Tx) error) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// All in the same order, or two could wait for each other.
	for _, f := range slices.Compact(slices.Sorted(slices.Values(files))) {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('post_files:' || $1, 0))`, f); err != nil {
			return err
		}
	}
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// publish makes a post of the user's with files that they uploaded. The same
// request again returns the same post, so after any error but errNoFile and a
// refusal of murmur's it is to be sent again.
func (p *posts) publish(ctx context.Context, user, request, text string, files []string) (*murmurv1.Post, error) {
	ctx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	content, holder := murmur.Everyone(text), "request:"+user+":"+request
	// Held before murmur is asked: from here on, no deletion of another post
	// with the same file takes it away.
	if err := p.with(ctx, files, func(tx *sql.Tx) error {
		for _, key := range files {
			f, err := p.files.File(ctx, key)
			if noFile(err) {
				return errNoFile
			}
			if err != nil {
				return err
			}
			if f.GetUploader() != user || f.GetPurpose() != postPurpose || f.GetStatus() != cratev1.FileStatus_FILE_STATUS_READY {
				return errNoFile
			}
			content.Attachments = append(content.Attachments, &murmurv1.Attachment{Key: key, ContentType: f.GetContentType()})
			if _, err := tx.ExecContext(ctx, `INSERT INTO post_files VALUES ($1, $2, now() + $3 * interval '1 second')
				ON CONFLICT (file, holder) DO UPDATE SET until = excluded.until`, key, holder, unusedFor.Seconds()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// In the user's place, so that murmur's limits of a user hold.
	made, err := p.feed.CreatePost(murmur.ForUser(ctx, user), &murmurv1.CreatePostRequest{RequestId: request, Content: content})
	if err != nil {
		// There may be a post all the same. The files stay held, until the
		// request is sent again, murmur tells of the post, or they are unused
		// for long enough.
		return nil, err
	}
	// Those of the post, which are others when the request came before.
	post, has := made.GetPost(), files
	for _, a := range made.GetPost().GetContent().GetAttachments() {
		has = append(has, a.GetKey())
	}
	return post, p.with(ctx, has, func(tx *sql.Tx) error {
		if err := use(ctx, tx, post.GetId(), has[len(files):]); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM post_files WHERE holder = $1`, holder); err != nil {
			return err
		}
		return p.clean(ctx, tx, has[len(files):]) // when the post is deleted already
	})
}

// use records that a post has files, unless it was deleted.
func use(ctx context.Context, tx *sql.Tx, post string, files []string) error {
	for _, f := range files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO post_files (file, holder) SELECT $1, 'post:' || $2::text
			WHERE NOT EXISTS (SELECT FROM deleted_posts WHERE post = $2) ON CONFLICT DO NOTHING`, f, post); err != nil {
			return err
		}
	}
	return nil
}

// noFile reports whether crate has no such file, or cannot have one.
func noFile(err error) bool {
	c := status.Code(err)
	return c == codes.NotFound || c == codes.InvalidArgument
}

// clean deletes those of the files that are for posts and in none. Call it
// with them locked.
func (p *posts) clean(ctx context.Context, tx *sql.Tx, files []string) error {
	for _, key := range files {
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM post_files WHERE file = $1 AND (until IS NULL OR until > now()))`, key).Scan(&held); err != nil {
			return err
		}
		if held {
			continue
		}
		f, err := p.files.File(ctx, key)
		if noFile(err) || err == nil && f.GetPurpose() != postPurpose {
			continue
		}
		if err != nil {
			return err
		}
		// The table may not know the latest posts, after it was restored from
		// a backup, or while murmur's word of them is late.
		post, err := p.postWith(ctx, f)
		if err != nil {
			return err
		}
		if post != "" {
			if err := use(ctx, tx, post, []string{key}); err != nil {
				return err
			}
			continue
		}
		if err := p.files.Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// postWith asks murmur for a post of the uploader's that has the file, and
// returns its ID, or "".
func (p *posts) postWith(ctx context.Context, f *cratev1.File) (string, error) {
	in := &murmurv1.ListPostsRequest{Author: f.GetUploader(), PageSize: 100}
	for {
		page, err := p.feed.ListPosts(murmur.ForUser(ctx, f.GetUploader()), in)
		if err != nil {
			return "", err
		}
		for _, post := range page.GetPosts() {
			if slices.ContainsFunc(post.GetContent().GetAttachments(), func(a *murmurv1.Attachment) bool { return a.GetKey() == f.GetKey() }) {
				return post.GetId(), nil
			}
		}
		if in.PageToken = page.GetNextPageToken(); in.PageToken == "" {
			return "", nil
		}
	}
}

// events are the app's part in murmur's. Each may come twice, late, and in
// any order; one whose handling fails comes again.
func (p *posts) events() murmur.Events {
	return murmur.Events{PostCreated: p.created, PostDeleted: p.deleted}
}

// created records a post whose making the app did not see the end of, since
// it crashed or murmur's answer was lost.
func (p *posts) created(ctx context.Context, m event.Message[event.PostData]) error {
	files := attached(m)
	return p.with(ctx, files, func(tx *sql.Tx) error { return use(ctx, tx, m.Data.PostID, files) })
}

// deleted deletes the files that were in the post alone. When crate or murmur
// cannot be asked, nothing is recorded, and the event comes again.
func (p *posts) deleted(ctx context.Context, m event.Message[event.PostData]) error {
	files := attached(m)
	return p.with(ctx, files, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO deleted_posts VALUES ($1) ON CONFLICT DO NOTHING`, m.Data.PostID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM post_files WHERE holder = 'post:' || $1::text`, m.Data.PostID); err != nil {
			return err
		}
		return p.clean(ctx, tx, files)
	})
}

func attached(m event.Message[event.PostData]) (files []string) {
	for _, a := range m.Data.Attachments {
		files = append(files, a.Key)
	}
	return files
}

// tidy calls sweep now and then until ctx ends.
func (p *posts) tidy(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(unusedFor / 2):
		}
		if err := p.sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("unused files stay for now", slog.Any("error", err))
		}
	}
}

// sweep deletes the files that were uploaded for a post and never got into
// one, of which no event tells, and forgets what is over.
func (p *posts) sweep(ctx context.Context) error {
	if _, err := p.db.ExecContext(ctx, `DELETE FROM post_files WHERE until < now()`); err != nil {
		return err
	}
	if _, err := p.db.ExecContext(ctx, `DELETE FROM deleted_posts WHERE at < now() - $1 * interval '1 second'`, deletedFor.Seconds()); err != nil {
		return err
	}
	var failed error
	for f, err := range p.files.List(ctx, crate.ListOptions{Purpose: postPurpose}) {
		if err != nil {
			return errors.Join(failed, err)
		}
		if time.Since(f.GetCompleteTime().AsTime()) > unusedFor {
			failed = errors.Join(failed, p.drop(ctx, f.GetKey()))
		}
	}
	return failed
}

func (p *posts) drop(ctx context.Context, file string) error {
	ctx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	return p.with(ctx, []string{file}, func(tx *sql.Tx) error { return p.clean(ctx, tx, []string{file}) })
}

type postRequest struct {
	// ID names the request, so that one sent again makes no second post.
	ID    string   `json:"id"`
	Text  string   `json:"text"`
	Files []string `json:"files"` // their keys at crate
}

// post is the one call of the feed that the app takes itself. A post cannot
// be changed: to do so, a client makes another, with the files that stay and
// the new ones, and then deletes the first.
func (a *app) post(w http.ResponseWriter, r *http.Request) {
	who, _ := ward.FromContext(r.Context())
	var in postRequest
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in) != nil || in.ID == "" || len(in.Files) > 20 {
		refuse(w, 400, "bad_request")
		return
	}
	post, err := a.posts.publish(r.Context(), who.UserID, in.ID, in.Text, in.Files)
	if errors.Is(err, errNoFile) {
		refuse(w, 409, "no_such_file")
		return
	}
	switch status.Code(err) {
	case codes.OK:
		reply(w, 200, map[string]string{"id": post.GetId()})
	case codes.InvalidArgument, codes.FailedPrecondition:
		refuse(w, 400, "post_refused")
	case codes.NotFound: // the request made a post that is deleted
		refuse(w, 409, "deleted")
	case codes.PermissionDenied: // whom ward deleted, while their last token works
		refuse(w, 403, "forbidden")
	case codes.ResourceExhausted:
		refuse(w, 429, "too_many_posts")
	default:
		slog.Error("no post", slog.String("user", who.UserID), slog.Any("error", err))
		refuse(w, 503, "posts_unavailable")
	}
}
