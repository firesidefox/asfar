package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/stretchr/testify/require"
)

func fixtureLink() aftersales.PublishedLink {
	return aftersales.PublishedLink{
		ProductID: "nsag", SourceRef: "kb/chunk", Revision: strings.Repeat("a", 64),
		Title: "升级路线查询", URL: "https://docs.example.org/guide/upgrade",
	}
}

func TestPublishedLinksAreOptionalAndCheckedOffline(t *testing.T) {
	path, _ := databaseFixture(t)
	state := cli(t, path, "provision", "", true)
	cli(t, path, "check", state.ChannelID, true)

	file := filepath.Join(t.TempDir(), "tmp-20261218-published-links.json")
	cli(t, path, "check", state.ChannelID, false, "-published-links", filepath.Base(file))
	cli(t, path, "check", state.ChannelID, false, "-published-links", file)
	links := []aftersales.PublishedLink{fixtureLink()}
	data, err := json.Marshal(links)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, data, 0600))
	cli(t, path, "check", state.ChannelID, true, "-published-links", file)
	cfg, closeSources, err := (options{publishedLinks: file}).supplements()
	require.NoError(t, err)
	defer closeSources()
	require.Equal(t, links, cfg.ReplyLinks)
	require.NoError(t, os.WriteFile(file, []byte("secret-malformed"), 0600))
	cli(t, path, "check", state.ChannelID, false, "-published-links", file)
}

func TestPublishedLinkSentOnceApartFromUntrustedMarkdown(t *testing.T) {
	o := options{maxBytes: 4096, maxMentions: 1}
	link := fixtureLink()
	d := aftersales.Delivery{Composed: true, Webhook: "test-channel", Link: &link,
		Text:   "**按版本查看升级路线。** [外站](https://untrusted.example/bad)〔nsag · 升级指引.md〕",
		Footer: "说明 https://untrusted.example/tail"}
	var sent []string
	post := func(_ context.Context, req dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		require.NoError(t, req.ValidatePayload())
		require.Equal(t, d.Webhook, req.Webhook)
		require.Empty(t, req.AtUserIDs)
		sent = append(sent, req.Text)
		return dingtalk.SupportReceipt{Status: "sent"}, nil
	}
	require.NoError(t, o.validateDelivery(d))
	require.Equal(t, "sent", o.sender(post)(t.Context(), d).Status)
	require.Len(t, sent, 1)
	require.NotContains(t, sent[0], "untrusted.example")
	require.Equal(t, 1, strings.Count(sent[0], "https://"))
	require.Contains(t, sent[0], "\n\n["+link.Title+"]("+link.URL+")\n\n**来源** NSAG · 升级指引")
	require.NotContains(t, sent[0], link.SourceRef)
	require.NotContains(t, sent[0], link.Revision)

	// The service, not the sender, decides whether to omit the link.
	o.maxBytes = len(sent[0])
	require.Error(t, o.validateDelivery(d))
	require.Equal(t, "blocked", o.sender(post)(t.Context(), d).Status)
	require.Len(t, sent, 1)
}

func TestPublishedLinkRequiresMatchingComposedReply(t *testing.T) {
	link := fixtureLink()
	d := aftersales.Delivery{Text: "**核对版本。**〔nsag · 已发布手册〕", Composed: true}
	plain := groupMarkdown(d)
	for _, bad := range []string{"http://docs.example.org/guide", "https://user:pass@docs.example.org/guide", link.URL + "?token=hidden", link.URL + "#fragment"} {
		invalid := link
		invalid.URL = bad
		d.Link = &invalid
		require.Equal(t, plain, groupMarkdown(d))
	}
	d.Link = &link
	link.ProductID = "other"
	require.Equal(t, plain, groupMarkdown(d))
	link.ProductID = "nsag"
	d.Composed = false
	require.NotContains(t, groupMarkdown(d), link.URL)
	d.Composed = true
	d.ProductID, d.AtUserIDs = "nsag", []string{"staff"}
	require.Equal(t, plain, groupMarkdown(d))
	d.ProductID, d.AtUserIDs, d.Text = "", nil, "没有有效来源"
	require.Empty(t, groupMarkdown(d))
}
