package aftersales_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Use the same verified visual bundle as a live run. These decisions are
// scripted to exercise the service boundary, not to score a vision model.
func TestPublishedNSAGVisualFollowups(t *testing.T) {
	if *nsagVisual == "" || *nsagLive != "" || *nsagMiniMax != "" || *nsagLocal != "" {
		t.Skip("select the synthetic visual suite and a local publication")
	}
	turns, images, err := readNSAGBundle(*nsagInput, *nsagVisual)
	require.NoError(t, err)
	require.Len(t, turns, 9)
	require.Len(t, images, 3)
	pos := 0
	for _, id := range []string{"SYN-20261220-VISUAL-F12-001", "SYN-20261220-VISUAL-HA-001",
		"SYN-20261220-VISUAL-UPLOAD-001", "SYN-20261220-VISUAL-BARE-001"} {
		for _, question := range fixtureQuestions(t, id) {
			turn := turns[pos]
			require.Equal(t, id, turn.Case)
			if question == "[仅发送图片]" {
				require.Len(t, turn.Images, 1)
				question = ""
			}
			require.Equal(t, question, turn.User)
			pos++
		}
	}
	require.Equal(t, len(turns), pos)
	c := publishedPilot(t)(t)
	c.Snapshot = "scripted-visual/" + c.Snapshot
	helper := filepath.Join(filepath.Dir(os.Getenv("WEKNORA_B10_SQLITE")), "..", "bin", "aftersales-ocr")
	require.NoError(t, images.configure(&c, helper, *nsagDirect))
	out, err := os.OpenFile(*nsagOut, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	require.NoError(t, err)
	defer func() { require.NoError(t, out.Close()) }()

	var seen [][32]byte
	var selected codex.Option
	// Turns 3 and 6 ask only which fields to capture. Verify them as
	// host replies, and keep the original turn numbers for the SDK calls.
	sdkTurns := []int{1, 2, 4, 5, 7, 8, 9}
	calls, repairs, turn := 0, 0, 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			require.Contains(t, []int{2, 7, 9}, turn)
			require.True(t, strings.Contains(in.Prompt, "upstream_status"))
			require.True(t, strings.Contains(in.Prompt, "逐个请求"))
			require.False(t, strings.Contains(in.Prompt, "完整菜单路径"))
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**两条失败请求需要分别核对。**\n\n1. app.js 返回 403，先对照访问日志中的 status 与 upstream_status，不能仅凭状态码判断拒绝来源。\n2. theme.css 返回 404，请比对请求路径与上游收到的 URI。"
			return r, nil
		}
		var p struct {
			Images   []codex.Option             `json:"images"`
			Site     catalog.Observations       `json:"observations"`
			Previous *struct{ Original string } `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Less(t, calls, len(sdkTurns))
		turn = sdkTurns[calls]
		require.Len(t, p.Images, []int{1, 1, 0, 2, 1, 0, 1, 1, 1}[turn-1])
		if *nsagDirect {
			for _, file := range in.Images {
				raw, err := os.ReadFile(file)
				require.NoError(t, err)
				seen = append(seen, sha256.Sum256(raw))
			}
		} else {
			var decoded struct {
				Images []struct {
					Text string `json:"ocr_text"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &decoded))
			for _, pic := range decoded.Images {
				require.NotEmpty(t, pic.Text)
				seen = append(seen, sha256.Sum256([]byte(pic.Text)))
			}
		}
		calls++
		if turn != 2 && turn != 7 && turn != 9 {
			require.NotContains(t, in.Prompt, "反向代理多路径资源与静态路径排查.md")
		}
		switch turn {
		case 1, 8:
			require.Nil(t, p.Previous)
			require.Empty(t, p.Site)
			require.NotContains(t, in.Prompt, "[仅发送图片]")
			if turn == 1 || !*nsagDirect {
				require.True(t, strings.Contains(in.Prompt, `"screen_intake":true`))
				require.False(t, strings.Contains(in.Prompt, `"product_skills"`))
				require.Nil(t, in.MCP)
			} else {
				require.Contains(t, in.Prompt, `"screen_task":"identify_image"`)
				require.NotNil(t, in.MCP, "the group router can still inspect its default product")
			}
			selected = p.Images[0]
			return ask("product", "请确认产品及版本。"), nil
		case 2, 9:
			require.Empty(t, in.ThreadID)
			if turn == 9 && !*nsagDirect {
				// The OCR path can search from the first caption. With a
				// confirmed raw panel, the host has opened both checks.
				require.NotNil(t, in.MCP)
			}
			require.NotNil(t, p.Previous)
			require.Equal(t, turns[turn-2].User, p.Previous.Original)
			require.Equal(t, selected, p.Images[0])
			require.Len(t, p.Site, 1)
			o := p.Site[0]
			require.Equal(t, selected.ObjectRef, o.ObjectRef)
			require.Equal(t, "nsag", o.ProductID)
			require.Equal(t, "7.0.29.2", o.Version)
			if !*nsagDirect {
				for _, term := range []string{"403", "404", "app.js", "theme.css"} {
					require.True(t, strings.Contains(in.Prompt, term), "missing F12 marker %s", term)
				}
			}
			return visualProxyCheck(t, in, o.ObjectRef, turn == 2 || *nsagDirect), nil
		case 4:
			require.NotNil(t, p.Previous)
			require.Equal(t, turns[2].User, p.Previous.Original)
			selected = p.Images[1]
			r := ask("affected_object", "请确认要查哪一张图对应的设备。")
			p.Images[0].Label, p.Images[1].Label = "第一张", "第二张"
			r.AnswerItems[0].Options = p.Images
			return r, nil
		case 5:
			require.NotNil(t, p.Previous)
			require.Equal(t, selected, p.Images[0])
			require.Equal(t, 2, p.Images[0].ImageNo)
			for _, o := range p.Site {
				require.Empty(t, o.Version, "displayed version is not an installed release")
			}
			return ask("version", "请核对第二张图对应设备的完整升级记录及补丁。"), nil
		default:
			require.NotNil(t, p.Previous)
			require.Equal(t, turns[5].User, p.Previous.Original)
			require.Len(t, p.Site, 1)
			o, pic := p.Site[0], p.Images[0]
			require.Equal(t, o.ObjectRef, pic.ObjectRef)
			require.NotEqual(t, o.Source, pic.MessageRef)
			require.Equal(t, "nsag", o.ProductID)
			require.Equal(t, "7.0.29.2", o.Version)
			return visualProxyCheck(t, in, o.ObjectRef, true), nil
		}
	})
	replayNSAG(t, c, turns, out)
	require.Equal(t, len(sdkTurns), calls)
	require.Equal(t, 3, repairs, "reject the unsupported denial layer in all three F12 drafts")
	data, err := os.ReadFile(*nsagOut)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(data), `"stage":"screen_capture","outcome":"pair"`))
	require.Equal(t, 1, strings.Count(string(data), `"stage":"screen_capture","outcome":"network"`))
	require.Contains(t, string(data), "保留完整页签列表")
	// The raw-image stub supplies selection options only. Never infer
	// missing tabs from a file name. The OCR arm has the actual tab rows.
	if *nsagDirect {
		require.NotContains(t, string(data), "移动接入VPN")
	} else {
		require.Contains(t, string(data), "第一张（主机）可见「移动接入VPN」")
		require.Contains(t, string(data), "第二张（备机）未读到「移动接入VPN」")
	}
	require.Contains(t, string(data), "保留请求路径、状态码和响应类型")
	require.True(t, strings.Contains(string(data), `"stage":"guidance","outcome":"menu_inference"`))
	require.True(t, strings.Contains(string(data), `"stage":"repair","outcome":"accepted"`))
	require.False(t, strings.Contains(string(data), "说明是后端接口拒绝"))
	require.Len(t, seen, 8)
	require.Equal(t, seen[0], seen[6])
	require.Equal(t, seen[6], seen[7])
	require.Equal(t, seen[0], seen[1])
	require.Equal(t, seen[0], seen[5])
	require.NotEqual(t, seen[2], seen[3])
	require.Equal(t, seen[3], seen[4])
}

func visualProxyCheck(t *testing.T, in codex.Input, object string, supplement bool) codex.Result {
	t.Helper()
	var prompt struct {
		ReviewOnly bool `json:"screen_review_only"`
		Manual     []struct {
			ID   string `json:"evidence_id"`
			Text string `json:"passage"`
		} `json:"manual"`
	}
	require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
	require.Len(t, prompt.Manual, 2)
	require.Contains(t, prompt.Manual[0].Text, "upstream_status")
	require.Contains(t, prompt.Manual[1].Text, "完整失败请求")
	require.Contains(t, prompt.Manual[1].Text, "URI")
	require.NotEmpty(t, prompt.Manual[0].ID)
	require.NotEmpty(t, prompt.Manual[1].ID)
	require.NotEqual(t, prompt.Manual[0].ID, prompt.Manual[1].ID)
	require.Equal(t, supplement, prompt.ReviewOnly)
	denialDraft := func(id string) codex.Result {
		r := guide(id)
		r.AnswerItems[0].Text = "**截图显示 HTTP 403，说明是后端接口拒绝。** 先用 F12 失败请求对照用户访问日志中的 status、upstream_status 与上游收到的 URI。"
		return r
	}
	if supplement {
		require.Nil(t, in.MCP)
		require.Empty(t, in.ThreadID)
		return denialDraft(prompt.Manual[0].ID)
	}
	var result retrieval.Result
	query := map[string]any{"product_id": "nsag", "object_ref": object, "query": "反向代理多路径资源与静态路径排查"}
	require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge", query)), &result))
	require.Equal(t, "7.0.29.2", result.Version)
	for _, e := range result.Evidence {
		if !e.Readable || !strings.Contains(e.Title, "静态路径排查") {
			continue
		}
		var page struct {
			Passages []struct {
				ID   string `json:"evidence_id"`
				Text string
			}
		}
		args := map[string]any{"product_id": "nsag", "object_ref": object, "document_id": e.DocumentID, "start": max(1, e.MatchStart)}
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "read_document", args)), &page))
		for _, part := range page.Passages {
			if strings.Contains(part.Text, "upstream_status") && strings.Contains(part.Text, "URI") {
				return denialDraft(part.ID)
			}
		}
	}
	t.Fatal("no scoped original for the static resource check")
	return codex.Result{}
}
