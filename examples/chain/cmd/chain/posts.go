package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// file is one that a user uploaded.
type file struct {
	key, url string // url reads it from the storage for an hour, while it is there
}

// upload sends a file to the storage as a client does, to the address that
// crate signed.
func (s *suite) upload(u *user, purpose string, body []byte) (f file, err error) {
	up, err := u.as(s.ctx, "POST", filesURL+"/uploads", map[string]any{"purpose": purpose, "contentType": "image/png", "size": len(body)})
	if err == nil && up.status != 200 {
		err = fmt.Errorf("crate allowed no upload: %s", up)
	}
	if err != nil {
		return f, err
	}
	f.key = up.str("file", "key")
	parts, _ := up.get("parts").([]any)
	if len(parts) != 1 {
		return f, fmt.Errorf("the upload has %d parts", len(parts))
	}
	part := parts[0].(map[string]any)
	h := map[string]string{}
	signed, _ := part["headers"].(map[string]any)
	for k, v := range signed {
		h[k] = fmt.Sprint(v)
	}
	_, err = must(s.ctx, 200, fmt.Sprint(part["method"]), fmt.Sprint(part["url"]), h, body)
	return f, err
}

func (s *suite) complete(u *user, f *file) error {
	a, err := u.as(s.ctx, "POST", filesURL+"/"+f.key+":complete", map[string]any{})
	if err == nil && a.status != 200 {
		err = fmt.Errorf("crate has no such upload: %s", a)
	}
	if err != nil {
		return err
	}
	f.url, err = s.address(u, f.key)
	return err
}

// address is where u may read the file with key.
func (s *suite) address(u *user, key string) (string, error) {
	a, err := u.as(s.ctx, "POST", filesURL+"/downloads", map[string]any{"keys": []string{key}})
	list, _ := a.get("downloads").([]any)
	if err == nil && (a.status != 200 || len(list) != 1) {
		err = fmt.Errorf("no address of %s: %s", key, a)
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprint(list[0].(map[string]any)["url"]), nil
}

// uploaded uploads files for posts, whose contents are their names.
func (s *suite) uploaded(u *user, names ...string) (files []file, err error) {
	for _, n := range names {
		f, err := s.upload(u, "post", []byte(n))
		if err := errors.Join(err, s.complete(u, &f)); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

func (s *suite) posting(u *user, id string, files ...file) (answer, error) {
	keys := []string{}
	for _, f := range files {
		keys = append(keys, f.key)
	}
	return u.as(s.ctx, "POST", appURL+"/api/posts", map[string]any{"id": id, "text": "Look at this: " + id, "files": keys})
}

func (s *suite) posted(u *user, id string, files ...file) (string, error) {
	a, err := s.posting(u, id, files...)
	if err == nil && (a.status != 200 || a.str("id") == "") {
		err = fmt.Errorf("the app made no post: %s", a)
	}
	return a.str("id"), err
}

// unposted deletes a post at murmur, past the app.
func (s *suite) unposted(u *user, id string) error {
	a, err := u.as(s.ctx, "DELETE", feedURL+"/posts/"+id, nil)
	return errors.Join(err, same("deleting "+id, a.status, 200))
}

// there fails unless the file is known to crate and in the storage, and gone
// unless it is in neither.
func (s *suite) there(f file) error { return s.at(f, 200) }
func (s *suite) gone(f file) error {
	return eventually(s.ctx, 20*time.Second, func() error { return s.at(f, 404) })
}

func (s *suite) at(f file, want int) error {
	return errors.Join(
		s.status("crate, for "+f.key, want, "GET", local(portCrateHTTP, "/v1/backend/files/"+f.key), bearer(s.secrets["CRATE_KEY"]), nil),
		s.status("the storage, for "+f.key, want, "GET", f.url, nil, nil))
}

// posts are of users of their own, so they run beside the checks of what
// models cost.
func (s *suite) posts() {
	var pia, quinn *user
	var unused, his file
	if !s.check("two more users, and a file that gets into no post", func() (string, error) {
		var err, err2 error
		if pia, err = s.signUp("pia", "en"); err != nil {
			return "", err
		}
		if quinn, err = s.signUp("quinn", "en"); err != nil {
			return "", err
		}
		mine, err := s.uploaded(pia, "unused")
		theirs, err2 := s.uploaded(quinn, "quinn's")
		if err := errors.Join(err, err2); err != nil {
			return "", err
		}
		unused, his = mine[0], theirs[0]
		return "", errors.Join(s.there(unused), s.there(his))
	}) {
		return
	}
	since := time.Now()
	s.check("upload, post, and another user sees it", func() (string, error) {
		files, err := s.uploaded(pia, "a cat")
		if err != nil {
			return "", err
		}
		id, err := s.posted(pia, "cat", files...)
		if err != nil {
			return "", err
		}
		a, err := quinn.as(s.ctx, "GET", feedURL+"/posts/"+id, nil)
		attached, _ := a.get("content", "attachments").([]any)
		if err != nil || len(attached) != 1 {
			return "", errors.Join(err, fmt.Errorf("quinn reads %s", a))
		}
		got := attached[0].(map[string]any)
		url, err := s.address(quinn, fmt.Sprint(got["key"]))
		if err != nil {
			return "", err
		}
		picture, err := must(s.ctx, 200, "GET", url, nil, nil)
		again, err2 := s.posted(pia, "cat", files...)
		return "sent again: the same post", errors.Join(err, err2, same("the file", string(picture.body), "a cat"), same("its type", fmt.Sprint(got["contentType"]), "image/png"), same("the post", again, id))
	})
	s.check("no post with a file that is not one's own and there", func() (string, error) {
		pending, err := s.upload(pia, "post", []byte("half"))
		avatar, err2 := s.upload(pia, "avatar", []byte("a face"))
		if err := errors.Join(err, err2, s.complete(pia, &avatar)); err != nil {
			return "", err
		}
		for what, f := range map[string]file{"another's": his, "one not completed": pending, "an avatar": avatar, "none": {key: pia.id + "/none"}, "nonsense": {key: "x"}} {
			a, err := s.posting(pia, "bad", f)
			if err := errors.Join(err, same(what, a.status, 409)); err != nil {
				return a.String(), err
			}
		}
		// Past the app there is no way to post, nor to delete a file.
		direct, err := pia.as(s.ctx, "POST", feedURL+"/posts", map[string]any{"requestId": "direct", "content": map[string]any{"text": "hi", "visibility": "VISIBILITY_EVERYONE"}})
		del, err2 := pia.as(s.ctx, "DELETE", filesURL+"/"+avatar.key, nil)
		if direct.status/100 != 4 || del.status/100 != 4 {
			err = errors.Join(err, fmt.Errorf("past the app: posting %d, deleting a file %d", direct.status, del.status))
		}
		return "another's, not completed, for something else, missing: 409", errors.Join(err, err2, s.there(his), s.there(avatar))
	})
	s.check("a file goes with the last post that has it", func() (string, error) {
		f, err := s.uploaded(pia, "kept", "replaced", "new")
		if err != nil {
			return "", err
		}
		kept, replaced, added := f[0], f[1], f[2]
		first, err := s.posted(pia, "first", kept, replaced)
		if err != nil {
			return "", err
		}
		// Changing a post: another one, and then the first goes.
		second, err := s.posted(pia, "second", kept, added)
		if err := errors.Join(err, s.unposted(pia, first), s.gone(replaced), s.there(kept), s.there(added)); err != nil {
			return "", err
		}
		// Every event again: the making of a post that is deleted among them.
		if err := s.murmurAgain(); err != nil {
			return "", err
		}
		if err := errors.Join(s.there(kept), s.there(added), s.unposted(pia, second), s.gone(kept), s.gone(added)); err != nil {
			return "", err
		}
		late, err := s.posting(pia, "late", kept)
		return "changed, and every event sent twice; then deleted", errors.Join(err, same("posting it once more", late.status, 409))
	})
	s.check("the backend takes a post down: its file goes too", func() (string, error) {
		f, err := s.uploaded(pia, "bad taste")
		if err != nil {
			return "", err
		}
		id, err := s.posted(pia, "taste", f...)
		if err != nil {
			return "", err
		}
		return "", errors.Join(s.status("taking it down", 200, "POST", local(portMurmurHTTP, "/v1/backend/posts/"+id+":delete"), bearer(s.secrets["MURMUR_KEY"]), map[string]any{"reason": "rule 3"}), s.gone(f[0]))
	})
	s.check("an account is deleted: nothing of it stays", func() (string, error) {
		f, err := s.uploaded(quinn, "one", "two")
		if err != nil {
			return "", err
		}
		id, err := s.posted(quinn, "one", f[0])
		pias, err2 := s.uploaded(pia, "pia's")
		if err := errors.Join(err, err2); err != nil {
			return "", err
		}
		hers, err := s.posted(pia, "hers", pias...)
		if err != nil {
			return "", err
		}
		c, err := quinn.as(s.ctx, "POST", feedURL+"/posts/"+hers+"/comments", map[string]any{"requestId": "c", "text": "nice"})
		if err := errors.Join(err, same("commenting", c.status, 200)); err != nil {
			return c.String(), err
		}
		a, err := quinn.as(s.ctx, "POST", wardIssuer+"/v1/me:delete", map[string]string{"password": quinn.password})
		if err := errors.Join(err, same("deleting the account", a.status, 200)); err != nil {
			return a.String(), err
		}
		// Their last token still works for a while, but not to post with.
		if err := eventually(s.ctx, 10*time.Second, func() error {
			return s.status("posting with the last token", 403, "POST", appURL+"/api/posts", bearer(quinn.access), map[string]any{"id": s.id("ghost"), "text": "still here"})
		}); err != nil {
			return "", err
		}
		if err := eventually(s.ctx, 20*time.Second, func() error {
			usage, err := must(s.ctx, 200, "GET", local(portCrateHTTP, "/v1/backend/usage?uploader="+quinn.id), bearer(s.secrets["CRATE_KEY"]), nil)
			post, err2 := pia.as(s.ctx, "GET", feedURL+"/posts/"+id, nil)
			comments, err3 := pia.as(s.ctx, "GET", feedURL+"/posts/"+hers+"/comments", nil)
			list, _ := comments.get("comments").([]any)
			left, err4 := s.sql("scribe", "SELECT count(*) FROM post_files WHERE file LIKE '"+quinn.id+"/%'")
			rows, err5 := s.sql("murmur", "SELECT count(*) FROM posts WHERE author = '"+quinn.id+"' AND deleted_at IS NULL")
			return errors.Join(err, err2, err3, err4, err5, same("files at crate", usage.num("files"), 0), same("the post", post.status, 404), same("comments", len(list), 0),
				same("files the app knows", strings.TrimSpace(left), "0"), same("posts at murmur", strings.TrimSpace(rows), "0"))
		}); err != nil {
			return "", err
		}
		return "posts, comments and files, posted or not; pia's stay", errors.Join(s.gone(his), s.gone(f[0]), s.gone(f[1]), s.there(pias[0]))
	})
	s.check("a file that got into no post is deleted", func() (string, error) {
		err := eventually(s.ctx, 45*time.Second, func() error { return s.at(unused, 404) })
		return time.Since(since).Round(time.Second).String() + " after its upload; a day, for people", err
	})
	s.pia = pia
}

// murmurAgain sends every event of murmur's again and waits until the app is
// through them.
func (s *suite) murmurAgain() error {
	nc, err := nats.Connect(fmt.Sprintf("nats://127.0.0.1:%d", portNATS))
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	if _, err := again(s.ctx, js, postStream); err != nil {
		return err
	}
	return s.postsHeard(js)
}

func (s *suite) postsHeard(js jetstream.JetStream) error {
	return eventually(s.ctx, 20*time.Second, func() error {
		c, err := js.Consumer(s.ctx, postStream, natsApp)
		if err != nil {
			return err
		}
		if i := c.CachedInfo(); i.NumPending > 0 || i.NumAckPending > 0 {
			return fmt.Errorf("%d events to go", i.NumPending+uint64(i.NumAckPending))
		}
		return nil
	})
}

// postsWithout is of posts while the app and crate are away.
func (s *suite) postsWithout() (string, error) {
	f, err := s.uploaded(s.pia, "deleted meanwhile", "crate away")
	if err != nil {
		return "", err
	}
	one, err := s.posted(s.pia, "meanwhile", f[0])
	two, err2 := s.posted(s.pia, "away", f[1])
	// A token to go on with: the app refreshes them.
	s.pia.mu.Lock()
	s.pia.expires = time.Time{}
	s.pia.mu.Unlock()
	_, err3 := s.pia.token(s.ctx)
	if err := errors.Join(err, err2, err3, s.stop("app", kill), s.unposted(s.pia, one), s.restart(s.ctx, "app"), s.gone(f[0])); err != nil {
		return "", err
	}
	if err := errors.Join(s.stop("crate", kill), s.unposted(s.pia, two)); err != nil {
		return "", err
	}
	refused, err := s.posting(s.pia, "without crate", f[1])
	time.Sleep(time.Second) // the app hears of it, and cannot delete the file
	return "", errors.Join(err, same("posting without crate", refused.status, 503), s.restart(s.ctx, "crate"), s.gone(f[1]))
}
