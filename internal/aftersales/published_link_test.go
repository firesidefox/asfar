package aftersales_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func approvedLink() a.PublishedLink {
	return a.PublishedLink{ProductID: "nsag", SourceRef: "manual/doc", Revision: "r1", Title: "升级路线与资料", URL: "https://docs.example.org/nsag/version-list/"}
}

func TestPublishedLinkManifest(t *testing.T) {
	good := approvedLink()
	path := filepath.Join(t.TempDir(), "tmp-20261218-approved-links.json")
	write := func(links ...a.PublishedLink) {
		data, err := json.Marshal(links)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0600))
	}
	write(good)
	links, err := a.LoadPublishedLinks(path)
	require.NoError(t, err)
	require.Equal(t, []a.PublishedLink{good}, links)
	write(good, good)
	_, err = a.LoadPublishedLinks(path)
	require.ErrorIs(t, err, a.ErrInput)
	for _, target := range []string{"", "http://docs.example.org/", "https://user:password@docs.example.org/doc",
		"https://docs.example.org/doc?token=secret", "https://docs.example.org/doc#fragment",
		"https://docs.example.org/doc)\n[spoof](target", "https://127.0.0.1/x", "https://docs.example.org/a/../b"} {
		link := good
		link.URL = target
		require.False(t, link.Valid(), target)
	}
	bad := good
	bad.Title = "入口](https://docs.example.org)"
	require.False(t, bad.Valid())
	bad = good
	bad.Version = "7.0.29.x"
	require.False(t, bad.Valid())
	bad.Version, bad.Section = "7.0.29.2", "1.热备模式\n其他章节"
	require.False(t, bad.Valid())
	manual := good
	manual.Title = "设备接入&管理台登录"
	manual.URL = "https://alidocs.dingtalk.com/i/nodes/Guide123?utm_scene=team_space"
	require.True(t, manual.Valid())
	for _, url := range []string{
		manual.URL + "&token=123", "https://docs.example.org/i/nodes/a?utm_scene=team_space",
		"https://alidocs.dingtalk.com/test?utm_scene=team_space",
		"https://alidocs.dingtalk.com/i/nodes/a?utm_scene=team_space#secret",
	} {
		manual.URL = url
		require.False(t, manual.Valid(), url)
	}
}

func TestPublishedLinkScopedToCurrentVersionAndFinalSection(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = pair(t)
	all := retrieval.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: all}}
	const excerpt = "双机部署参考[《双机配置手册》](【已隐藏】，第四部分“1.热备模式”。已建集群请核对业务状态。"
	const visible = "双机部署参考[《双机配置手册》]【已隐藏】，第四部分“1.热备模式”。已建集群请核对业务状态。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{
			ID: "doc", DocumentID: "ha", Title: "双机部署", GitPath: "ha.md", Content: excerpt, Original: excerpt, Approved: true, Revision: "r1", Scope: all,
		}}}}}})
	require.NoError(t, err)
	bind := approvedLink()
	bind.Title = "双机配置手册"
	bind.Version, bind.Section = "7.0.29.2", "1.热备模式"
	c.ReplyLinks = []a.PublishedLink{bind}
	const plan = "**双机部署参考第四部分“1. 热备模式”。**"
	const fault = "**已建集群请核对业务状态。**"
	var mode string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			var p struct{ Manual []struct{ Passage string } }
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Len(t, p.Manual, 1)
			require.Equal(t, visible, p.Manual[0].Passage)
			r := guide("ev_1")
			r.AnswerItems[0].Text = fault
			if mode == "repair_plan" {
				r.AnswerItems[0].Text = plan
			}
			return r, nil
		}
		var hits retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "双机部署"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotEmpty(t, hits.Evidence)
		require.Equal(t, visible, hits.Evidence[0].Excerpt)
		r := guide(hits.Evidence[0].ID)
		r.AnswerItems[0].Text = plan
		switch mode {
		case "fault":
			r.AnswerItems[0].Text = fault
		case "different":
			r.AnswerItems[0].Text = "**双机部署参考第四部分“11.热备模式”。**"
		case "repair", "repair_plan":
			r.AnswerItems[0].Text += " https://bad.example.org"
		}
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, version string
		link          bool
	}{
		{"current", "7.0.29.2", true}, {"old", "7.0.21.27", false}, {"unknown", "", false},
		{"fault", "7.0.29.2", false}, {"repair", "7.0.29.2", false}, {"different", "7.0.29.2", false},
		{"repair_plan", "7.0.29.2", true},
	} {
		mode = tc.name
		receive(t, s, message("m"+mode, mode, "NSAG "+tc.version+" 双机部署", 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.True(t, d.Composed, tc.name)
		require.Equal(t, tc.link, d.Link != nil, tc.name)
	}
}

func TestPublishedLinkIsBoundToFinalCitation(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	all := retrieval.Scope{All: true}
	const excerpt = "升级路线与资料用于查询升级包。[《升级路线与资料》](【已隐藏】"
	const plain = "诊断日志在系统诊断页导出。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{
			{ID: "doc", DocumentID: "list", Title: "升级手册", Original: excerpt, Content: excerpt, GitPath: "list.md", Approved: true, Revision: "r1", Scope: all},
			{ID: "logs", DocumentID: "log", Title: "诊断手册", Original: plain, Content: plain, GitPath: "log.md", Approved: true, Revision: "r1", Scope: all},
		}}}}})
	require.NoError(t, err)
	good := approvedLink()
	c.ReplyLinks = []a.PublishedLink{good}
	var mode string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, good.URL)
		if in.Repair {
			if mode == "fallback" {
				return codex.Result{}, codex.ErrResult
			}
			r := guide("ev_2")
			r.AnswerItems[0].Text = "**诊断日志在系统诊断页导出。**"
			return r, nil
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "升级路线与资料"})
		require.NotContains(t, raw, good.URL)
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotEmpty(t, hits.Evidence)
		r := guide(hits.Evidence[0].ID)
		item := &r.AnswerItems[0]
		item.Text = "**升级路线与资料用于查询升级包。**"
		switch mode {
		case "uncited":
			item.EvidenceIDs = []string{lookup(t, in).ID}
			item.Text = "**诊断日志在系统诊断页导出。**"
		case "repair", "fallback":
			item.EvidenceIDs = append(item.EvidenceIDs, lookup(t, in).ID)
			item.Text += " https://bad.example.org/x"
		}
		return r, nil
	})
	c.ValidateDelivery = func(d a.Delivery) error {
		if mode == "limit" && d.Link != nil {
			return errors.New("message limit")
		}
		return nil
	}
	s := open(t, c)
	c.ReplyLinks[0].URL = "https://changed.example.org/other"
	ask := func(id, text string, at int64) a.Delivery {
		receive(t, s, message(id, "one", text, at))
		process(t, s)
		d := deliver(t, s, "sent")
		require.NotContains(t, d.Text, "https://")
		return d
	}
	const q = "升级路线的链接发我"
	require.Equal(t, &good, ask("q", q, 100).Link)
	require.Equal(t, &good, ask("repeat", "再发一次", 110).Link)
	for i, name := range []string{"uncited", "repair", "fallback", "limit"} {
		mode = name
		d := ask(name, q, int64(120+i))
		require.Nil(t, d.Link, mode)
		require.Equal(t, mode != "fallback", d.Composed)
	}
	mode = ""
	for i, name := range []string{"product", "revision", "passage", "title"} {
		link := good
		switch name {
		case "product":
			link.ProductID = "other"
		case "revision":
			link.Revision = "r2"
		case "passage":
			link.SourceRef = "manual/logs"
		case "title":
			link.Title = "其他入口"
		}
		c.ReplyLinks = []a.PublishedLink{link}
		s = open(t, c)
		require.Nil(t, ask(name, q, int64(140+i)).Link, name)
	}
	// A new process must not resolve a queued link index against a different
	// manifest, even if the new manifest has the same number of entries.
	c.ReplyLinks = []a.PublishedLink{good}
	s = open(t, c)
	receive(t, s, message("queued", "one", q, 160))
	process(t, s)
	c.ReplyLinks[0].URL = "https://changed.example.org/replacement"
	s = open(t, c)
	ok, err := s.Deliver(t.Context(), func(context.Context, a.Delivery) a.Confirmation {
		t.Fatal("queued delivery was not invalidated")
		return a.Confirmation{}
	})
	require.NoError(t, err)
	require.True(t, ok)
}
