package main

import (
	"errors"
	"fmt"
	"time"
)

// bellOperator makes the ward app of bell's console, and an operator in it.
func (s *suite) bellOperator() error {
	apps := local(portWardHTTP, "/v1/apps")
	a, err := must(s.ctx, 200, "POST", apps, s.admin(), map[string]string{"name": "bell"})
	if err != nil {
		return err
	}
	console := a.str("appId")
	s.secrets["BELL_CONSOLE"] = console
	k, err := must(s.ctx, 200, "POST", apps+"/"+console+"/secretKeys", s.admin(), map[string]any{})
	if err != nil {
		return err
	}
	const password = "correct horse battery bell"
	made, err := must(s.ctx, 200, "POST", apps+"/"+console+"/users", s.admin(), map[string]any{"username": "bell-ops", "password": password})
	if err != nil {
		return err
	}
	if _, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/users/"+made.str("userId")+":setRoles"), bearer(k.str("secret")),
		map[string]any{"roles": []string{"bell.admin"}}); err != nil {
		return err
	}
	// Straight to ward: quay is not up yet.
	login, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/sessions:login"), map[string]string{"X-Ward-App": console},
		map[string]string{"identifier": "bell-ops", "password": password})
	if err != nil {
		return err
	}
	s.bellOps = login.str("accessToken")
	return nil
}

// setupBell sets the example app up at bell, by the calls of bell's console.
func (s *suite) setupBell() (string, error) {
	type obj = map[string]any
	admin := func(method, path string, in any) (answer, error) {
		return must(s.ctx, 200, method, local(portBellHTTP, "/v1/admin/apps"+path), bearer(s.bellOps), in)
	}
	app := "/" + s.app
	text := func(channel, locale string, words obj) obj {
		words["channel"], words["locale"] = "CHANNEL_"+channel, locale
		return words
	}
	charge := obj{"category": "usage", "channels": []string{"CHANNEL_EMAIL", "CHANNEL_INBOX"}, "texts": []obj{
		text("EMAIL", "en", obj{"subject": "You used {amount} USD", "text": "Request {request} used {amount} USD of your credit. {left} USD is left."}),
		text("INBOX", "en", obj{"title": "You used {amount} USD", "body": "{left} USD is left."}),
		text("EMAIL", "zh-CN", obj{"subject": "本次使用 {amount} 美元", "text": "请求 {request} 使用了 {amount} 美元余额，还剩 {left} 美元。"}),
		text("INBOX", "zh-CN", obj{"title": "本次使用 {amount} 美元", "body": "还剩 {left} 美元。"}),
	}}
	low := obj{"category": "usage", "channels": []string{"CHANNEL_EMAIL", "CHANNEL_INBOX", "CHANNEL_FEISHU"}, "texts": []obj{
		text("EMAIL", "en", obj{"subject": "Your credit has run out", "text": "You have {left} USD left, which is not enough for another request. Top up to go on."}),
		text("INBOX", "en", obj{"title": "Your credit has run out", "body": "{left} USD is left."}),
		text("FEISHU", "en", obj{"text": "A customer ran out of credit: {left} USD left."}),
		text("EMAIL", "zh-CN", obj{"subject": "余额不足", "text": "余额只剩 {left} 美元，不够再发一次请求。请充值后继续使用。"}),
		text("INBOX", "zh-CN", obj{"title": "余额不足", "body": "还剩 {left} 美元。"}),
		text("FEISHU", "zh-CN", obj{"text": "有客户余额不足：还剩 {left} 美元。"}),
	}}
	added, err := admin("POST", "", obj{"appId": s.app, "defaultLocale": "en"})
	if err != nil {
		return "", err
	}
	for _, c := range []struct {
		method, path string
		in           any
	}{
		{"PUT", app, obj{"revision": added.str("revision"), "enabled": true, "defaultLocale": "en", "categories": []obj{{"name": "usage"}}}},
		{"POST", app + ":setWardKey", obj{"key": s.readKey}},
		{"PUT", app + "/channels/CHANNEL_EMAIL", obj{"enabled": true, "settings": obj{
			"addr": fmt.Sprintf("127.0.0.1:%d", portMailSMTP), "security": "none", "from": "Scribe <noreply@example.test>"}}},
		{"PUT", app + "/channels/CHANNEL_FEISHU", obj{"enabled": true, "secrets": obj{"groups.ops.url": local(portRobot, "/hook/ops")}}},
		{"POST", app + "/templates", obj{"name": "charge.posted", "content": charge}},
		{"POST", app + "/templates/charge.posted:publish", obj{"revision": "1"}},
		{"POST", app + "/templates", obj{"name": "credit.low", "content": low}},
		{"POST", app + "/templates/credit.low:publish", obj{"revision": "1"}},
	} {
		if _, err := admin(c.method, c.path, c.in); err != nil {
			return "", err
		}
	}
	key, err := admin("POST", app+"/keys", obj{"name": "scribe"})
	if err != nil {
		return "", err
	}
	if s.secrets["BELL_KEY"] = key.str("secret"); s.secrets["BELL_KEY"] == "" {
		return "", errors.New("bell made no key")
	}
	// Each replica takes a change within about a second; the one that made it,
	// at once.
	if err := eventually(s.ctx, 5*time.Second, func() error {
		return s.status("bell", 400, "POST", local(portBellHTTP, "/v1/notifications"), bearer(s.secrets["BELL_KEY"]), obj{})
	}); err != nil {
		return "", err
	}
	// Neither the app's own key nor another app's token changes a channel.
	path := local(portBellHTTP, "/v1/admin/apps"+app+"/channels/CHANNEL_EMAIL:disable")
	return "by an operator of bell's console, with nothing in its configuration file",
		s.status("bell", 401, "POST", path, bearer(s.secrets["BELL_KEY"]), obj{})
}
