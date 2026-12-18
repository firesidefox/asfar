package retrieval

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Fixed before retrieval. A hit must contain every marker of one alternative
// in a single published chunk. A title, an adjacent chunk or a fact in a
// reference-only file never suffices. Two formulations share each target.
type passageTarget struct {
	file  string
	terms []string
}

type ablationQuery struct {
	label, short, question string
	targets                []passageTarget
}

var passageQueries = []ablationQuery{
	{"heartbeat", "主备心跳 IP 互通", "双机提示心跳超时，两台网关如何检查彼此的心跳链路？", []passageTarget{
		{"双机与高可用.md", []string{"ip route get <对端心跳IP>", "ping -c"}},
		{"双机切换异常.md", []string{"对端心跳IP", "心跳 IP 互通"}},
	}},
	{"backend", "后端连接被拒绝", "反向代理报 502，电脑直连能访问，从哪台网关核实后端端口和网络路径？", []passageTarget{
		{"反向代理502与后端连接检查.md", []string{"实际处理请求的网关", "后端地址", "端口", "网络路径"}},
	}},
	{"host-field", "自定义 Host 字段", "HTTP 反向代理的后端请求头在哪里改 Host？", []passageTarget{
		{"反向代理请求头配置与发布.md", []string{"自定义 Host", "后端 HTTP 参数"}},
	}},
	{"host-live", "Host 保存 发布", "反向代理保存自定义 Host 后，怎么确认已发布到目标节点并在实际请求中生效？", []passageTarget{
		{"反向代理请求头配置与发布.md", []string{"目标节点是否接收", "后端收到的 Host"}},
	}},
	{"range", "Range 请求头丢失", "断点续传直连后端返回 206，走网关变成 200，怎样验证实际请求？", []passageTarget{
		{"静态数据缓存导致Range请求头丢失.md", []string{"Content-Range", "206", "直连后端带"}},
		{"静态数据缓存导致Range请求头丢失.md", []string{"Content-Range", "206", "经网关"}},
	}},
}

func (q ablationQuery) relevant(item *Item) bool {
	for _, target := range q.targets {
		if strings.HasSuffix(item.GitPath, "/"+target.file) && !slices.ContainsFunc(target.terms, func(s string) bool {
			return !strings.Contains(item.Content, s)
		}) {
			return true
		}
	}
	return false
}

type routeSample struct {
	name  string
	ranks []int
	times []time.Duration
}

func (s *routeSample) report(t *testing.T) {
	slices.Sort(s.times)
	var top1, top3, top5, top20 int
	var mrr float64
	for _, r := range s.ranks {
		if r == 0 || r > 20 {
			continue
		}
		if r == 1 {
			top1++
		}
		if r <= 3 {
			top3++
		}
		if r <= 5 {
			top5++
		}
		top20++
		mrr += 1 / float64(r)
	}
	t.Logf("%s ranks=%v hits@1/3/5/20=%d/%d/%d/%d n=%d MRR@20=%.3f timings=%d p50=%s p95=%s",
		s.name, s.ranks, top1, top3, top5, top20, len(s.ranks), mrr/float64(len(s.ranks)),
		len(s.times), s.times[(len(s.times)-1)/2].Round(time.Microsecond), s.times[(len(s.times)*95-1)/100].Round(time.Microsecond))
}

// CompareNSAGRoutes runs on an immutable publication. All modes include
// eligibility checks, route collection and fusion. Offline additionally
// includes the real local reranker, thresholds and evidence construction.
func CompareNSAGRoutes(t *testing.T, e *Engine, semantic bool) {
	if e.group != "D" || e.ranker != nil || len(e.spaces) > 0 {
		t.Fatal("expected local group D")
	}
	p, err := e.product("nsag")
	if err != nil {
		t.Fatal(err)
	}
	q := Query{ProductID: p.ID, Purpose: "answer", VersionRole: "current"}
	var gitKBs []string
	for i := range p.Bindings {
		b := &p.Bindings[i]
		for _, doc := range b.allowedItems(q) {
			if doc.Kind == "document" && doc.GitPath != "" {
				gitKBs = append(gitKBs, b.KBID)
				break
			}
		}
	}
	q.AllowedKBs = gitKBs
	if len(q.AllowedKBs) != 1 {
		t.Fatal("expected one accessible NSAG Git binding")
	}
	// First count eligible anchors without a version. Only rank once a
	// confirmed release is in scope. Never bypass the publication filters.
	for _, version := range []string{"", "7.0.29.2"} {
		q.Version = version
		pool := e.candidates(p, q)
		if len(pool["faq"])+len(pool["wiki"]) != 0 {
			t.Fatal("expected a document-only Git binding")
		}
		docs := map[string]bool{}
		gold := make([]int, len(passageQueries))
		var direct int
		for _, r := range pool["keyword"] {
			doc := r.item
			if doc.GitPath == "" {
				t.Fatal("unexpected non-Git chunk")
			}
			docs[doc.DocumentID] = true
			for i, probe := range passageQueries {
				if probe.relevant(doc) {
					gold[i]++
				}
			}
			s := doc.Content
			if strings.Contains(strings.ToLower(s), "ping") && strings.Contains(s, "后端") &&
				(strings.Contains(s, "主备") || strings.Contains(s, "两台") || strings.Contains(s, "两节点")) && !strings.Contains(s, "心跳") {
				direct++
			}
		}
		t.Logf("version=%q documents=%d chunks=%d eligible_targets=%v strict_ping_cooccurrences=%d", q.Version, len(docs), len(pool["keyword"]), gold, direct)
		if q.Version != "" && slices.Contains(gold, 0) {
			t.Fatal("one or more predefined targets are missing from this snapshot")
		}
	}
	var queries []string
	for _, probe := range passageQueries {
		queries = append(queries, probe.short, probe.question)
	}
	run := func(mode, text string) []hit {
		q.Query = text
		pool := e.candidates(p, q)
		if mode == "keyword" || mode == "vector" {
			pool = map[string][]row{mode: pool[mode]}
		}
		result := Result{Routes: map[string]string{}, Status: "empty", Verification: "clear"}
		hits := fuse(e.collect(t.Context(), q, pool, &result))
		if result.Status != "empty" {
			t.Fatalf("incomplete collection %s %s", mode, result.Status)
		}
		switch mode {
		case "offline":
			e.rerank(t.Context(), q, hits, &result)
			if result.Rerank != "offline" {
				t.Fatal("unexpected reranker")
			}
			hits = hits[:len(result.Evidence)]
		}
		return hits
	}
	samples := []routeSample{{name: "keyword"}, {name: "vector"}, {name: "RRF"}, {name: "offline"}}
	// Rotate order and discard the first pass. Do not count timing repeats
	// as additional relevance observations.
	for pass := 0; pass <= 8; pass++ {
		for i, query := range queries {
			for k := range samples {
				s := &samples[(k+pass+i)%len(samples)]
				start := time.Now()
				hits := run(s.name, query)
				elapsed := time.Since(start)
				rank := slices.IndexFunc(hits, func(h hit) bool { return passageQueries[i/2].relevant(h.source) }) + 1
				if pass == 0 {
					s.ranks = append(s.ranks, rank)
					continue
				}
				if rank != s.ranks[i] {
					t.Fatal("ranking changed between repeats")
				}
				s.times = append(s.times, elapsed)
			}
		}
	}
	for i := range samples {
		s := &samples[i]
		s.report(t)
		for n, query := range []string{"主机 ping 后端失败 备机正常", "两台 NSAG 升级后对同一后端做网络检测，主机 ping 不通但备机可以，怎么检查？"} {
			hits := run(s.name, query)
			var heartbeat int
			for _, h := range hits[:min(5, len(hits))] {
				if strings.Contains(h.source.Content, "心跳") {
					heartbeat++
				}
			}
			t.Logf("%s ping-probe=%d heartbeat_mentions@5=%d/%d", s.name, n+1, heartbeat, min(len(hits), 5))
		}
	}
	if semantic {
		compareLocalEmbedding(t, queries, run)
	}
}

// A separate candidate-only experiment. It cannot recover items outside
// either top-20 list, so this is not a whole-corpus semantic recall test.
func compareLocalEmbedding(t *testing.T, queries []string, run func(string, string) []hit) {
	client := http.Client{
		Transport: &http.Transport{Proxy: nil}, Timeout: 90 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	embed := func(texts []string) [][]float32 {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"model": "qwen3-embedding:0.6b", "input": texts, "truncate": false})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Post("http://127.0.0.1:11434/api/embed", "application/json", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var data struct{ Embeddings [][]float32 }
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&data) != nil || len(data.Embeddings) != len(texts) {
			t.Fatalf("invalid local embedding response (HTTP %d)", resp.StatusCode)
		}
		return data.Embeddings
	}
	vectors := map[*Item][]float32{}
	var unique []*Item
	for _, query := range queries {
		for _, h := range run("RRF", query) {
			if _, ok := vectors[h.source]; !ok {
				vectors[h.source] = nil
				unique = append(unique, h.source)
			}
		}
	}
	start := time.Now()
	for batch := range slices.Chunk(unique, 8) {
		var texts []string
		for _, d := range batch {
			texts = append(texts, d.Title+"\n"+d.Content)
		}
		for i, v := range embed(texts) {
			vectors[batch[i]] = v
		}
	}
	t.Logf("qwen3-embedding:0.6b precomputed %d candidate chunks in %s", len(vectors), time.Since(start).Round(time.Millisecond))
	s := routeSample{name: "RRF+local-cosine"}
	for i, query := range queries {
		start := time.Now()
		hits := run("RRF", query)
		qv := embed([]string{query})[0]
		for j, h := range hits {
			score, err := cosine(qv, vectors[h.source])
			if err != nil {
				t.Fatal(err)
			}
			hits[j].score = score
		}
		slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
		s.times = append(s.times, time.Since(start))
		s.ranks = append(s.ranks, slices.IndexFunc(hits, func(h hit) bool { return passageQueries[i/2].relevant(h.source) })+1)
	}
	s.report(t)
}
