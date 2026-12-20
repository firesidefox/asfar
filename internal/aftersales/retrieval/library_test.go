package retrieval

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReferenceTermsNeedOneReadablePage(t *testing.T) {
	lib, err := NewLibrary(map[string]string{
		"site/a.toml":          "note\nKong\n\n端口 60000",
		"site/b.toml":          "60000 与 kong",
		"site/kong/c.toml":     "管理接口 60000",
		"site/d.toml":          "60000",
		"site/e.toml":          "kong",
		"site/f.toml":          "kong\n" + strings.Repeat("x\n", 119) + "端口 60000",
		"site/g.toml":          "kong\n" + strings.Repeat("长", libraryCap) + "\n端口 60000",
		"site/h.toml":          strings.Repeat("长", 350) + "kong\n60000",
		"site/i.toml":          "Kong 端口 160000",
		"site/j.toml":          "Kong 端口 600001",
		"site/k.toml":          "Kong 7.0.21.27",
		"site-other/leak.toml": "kong 60000",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := lib.LookupReferences("./site", "kong 60000", 20)
	want := []ReferenceLocation{{"site/b.toml", 1}, {"site/kong/c.toml", 1}, {"site/h.toml", 1}, {"site/a.toml", 2}}
	if err != nil || got.MatchMode != "terms" || !slices.Equal(got.Locations, want) || strings.Contains(got.Text, "leak") {
		t.Fatalf("locations %v, error %v", got.Locations, err)
	}
	for _, loc := range got.Locations {
		page, err := lib.ReadReference(loc.Path, loc.Start, ReferencePageLines)
		if err != nil || !strings.Contains(page.Text, "60000") || !strings.Contains(strings.ToLower(loc.Path+page.Text), "kong") {
			t.Fatalf("incomplete page at %v: %v", loc, err)
		}
	}
	for _, query := range []string{"7.0.21.2 kong", "7.0.21.27 kong 60000", "kong 60000|unknown", "re:kong 60000", `"kong 60000"`} {
		got, err := lib.LookupReferences("site", query, 20)
		if err != nil || got.Text != "" || len(got.Locations) != 0 {
			t.Errorf("unexpected expansion %q: %v %v", query, got.Locations, err)
		}
	}
	// The exact phrase takes precedence even when looser matches occur first.
	got, err = lib.LookupReferences("", "kong 60000", 20)
	if err != nil || got.MatchMode != "" || !slices.Equal(got.Locations, []ReferenceLocation{{"site-other/leak.toml", 1}}) {
		t.Errorf("literal changed: %v", got)
	}
	for _, scope := range []string{"site/nothing", "../site", "/site", "site/a.toml:3"} {
		if _, err := lib.LookupReferences(scope, "kong 60000", 20); err != ErrLibraryFileUnavailable {
			t.Errorf("invalid scope %q: %v", scope, err)
		}
	}
	got, err = lib.LookupReferences("site/a.toml", "kong 60000", 1)
	if err != nil || got.Text != "" || len(got.Locations) != 0 {
		t.Errorf("partial group: %+v", got)
	}
}

func TestReferencePreviewShowsLateTerms(t *testing.T) {
	const prefix = "site/a.md:2: "
	line := "升级" + strings.Repeat("长K", 201) + "60443 4430 7.0.21.27 端口443 版本7.0.21.2 历史包由配置管理员确认"
	lib, err := NewLibrary(map[string]string{
		"site/a.md":  "标题\n" + line,
		"other/a.md": "历史包 配置管理员",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, mode, visible string
	}{
		{"历史包", "", "历史包"}, {"7.0.21.2", "", "版本7.0.21.2"},
		{"443", "", "端口443"}, {"历史包 配置管理员", "terms", "历史包 配置管理员"},
		{"升级 配置管理员", "terms", "升级 配置管理员"},
		{"升级|配置管理员", "", "升级 配置管理员"},
	} {
		r, err := lib.LookupReferences("site", tc.query, 1)
		if err != nil || r.MatchMode != tc.mode || !slices.Equal(r.Locations, []ReferenceLocation{{"site/a.md", 2}}) {
			t.Errorf("%s: %v, mode %q, error %v", tc.query, r.Locations, r.MatchMode, err)
			continue
		}
		body, ok := strings.CutPrefix(r.Text, prefix)
		if !ok || !utf8.ValidString(body) || utf8.RuneCountInString(body) > referencePreviewRunes {
			t.Fatalf("%s: invalid preview", tc.query)
		}
		for term := range strings.FieldsSeq(tc.visible) {
			if !strings.Contains(body, term) {
				t.Errorf("%s: hidden term %q", tc.query, term)
			}
		}
	}
	page, err := lib.ReadReference("site/a.md", 2, ReferencePageLines)
	if err != nil || page.Text != "2 "+line {
		t.Fatalf("original changed: %v", err)
	}
}

func TestReferenceAlternativesIncludeOnlyLateMatch(t *testing.T) {
	lib, err := NewLibrary(map[string]string{
		"0": strings.Repeat("长", 360) + " 低频",
		"a": strings.Repeat("高频\n", 25),
		"b": strings.Repeat("长", 360) + " 历史包",
	})
	if err != nil {
		t.Fatal(err)
	}
	text, locations, err := lib.SearchReferences("", "高频|历史包|低频", 3)
	want := []ReferenceLocation{{"0", 1}, {"a", 1}, {"b", 1}}
	if err != nil || !strings.Contains(text, "历史包") || !strings.Contains(text, "低频") || !slices.Equal(locations, want) {
		t.Fatalf("missing late alternative %v, %v", locations, err)
	}
}

func TestReferenceNumbersKeepTheirBoundaries(t *testing.T) {
	lib, err := NewLibrary(map[string]string{
		"a/60443.md": strings.Repeat("60443 60000\n", 25),
		"b":          "60443\n60443 和 443端口",
		"c":          "HTTP 4030\nHTTP 403\n耗时 1443ms\n耗时 443ms",
		"d":          "17.0.21.2\n7.0.21.27\n7.0.21.2.4\n版本7.0.21.2-patch01",
		"e":          "端口 4430\n端口 443",
		"f":          strings.Repeat("行\n", 444),
		"g":          "Kong\n版本 7.0.211.1\n版本 7.0.21.27",
		"h":          strings.Repeat("文", 347) + "4430\n" + strings.Repeat("文", 347) + "443",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, term string
		line       int
	}{
		{"a", "443", 0}, {"a", "6000", 0}, {"b", "443", 2}, {"b", "443端口", 2},
		{"c", "HTTP 403", 2}, {"c", "443ms", 4}, {"d", "7.0.21.2", 4},
		{"d", "版本7.0.21.2", 4}, {"d", "7.0.21", 2}, {"d", "7.0", 2},
		{"e", "端口 443", 2}, {"f", "443", 0},
		{"g", "7.0.21", 3}, {"g", "7.0.21 kong", 1}, {"h", "443", 2},
	} {
		got, err := lib.LookupReferences(tc.path, tc.term, 20)
		var want []ReferenceLocation
		if tc.line > 0 {
			want = []ReferenceLocation{{tc.path, tc.line}}
		}
		if err != nil || !slices.Equal(got.Locations, want) || (tc.line == 0) != (got.Text == "") {
			t.Errorf("%s %q: locations %v, want %v, error %v", tc.path, tc.term, got.Locations, want, err)
		}
	}
	// A line matching 60000 cannot reserve the 443 alternative through 60443.
	got, err := lib.LookupReferences("", "443|60000", 2)
	if err != nil || !slices.Equal(got.Locations, []ReferenceLocation{{"a/60443.md", 1}, {"b", 2}}) {
		t.Errorf("alternative locations %v, error %v", got.Locations, err)
	}
	for _, term := range []string{"443", "7.0.21.2"} {
		plain, err := lib.SearchFiles("", term, 1)
		explicit, _, reErr := lib.SearchReferences("", "re:"+term, 1)
		if err != nil || reErr != nil || plain == "" || plain != explicit {
			t.Errorf("changed raw search for %q: %q %q, %v %v", term, plain, explicit, err, reErr)
		}
	}
}

func TestReferenceAlternativesReserveReadableMatches(t *testing.T) {
	lib, err := NewLibrary(map[string]string{
		"manual/a.md":       strings.Repeat("证书\n", 25),
		"manual/b.md":       "入口\n请检查 UKey",
		"manual/c.md":       "终端 E42",
		"manual-extra/a.md": "外部 UKey E42",
	})
	if err != nil {
		t.Fatal(err)
	}
	const query = "证书 | uKEY | E42"
	text, locations, err := lib.SearchReferences("./manual", query, 3)
	want := []ReferenceLocation{{"manual/a.md", 1}, {"manual/b.md", 2}, {"manual/c.md", 1}}
	if err != nil || text != "manual/a.md:1: 证书\nmanual/b.md:2: 请检查 UKey\nmanual/c.md:1: 终端 E42" || !slices.Equal(locations, want) {
		t.Fatalf("alternatives %q locations %v, error %v", text, locations, err)
	}
	// Literal file search and explicit regular expressions retain grep order.
	const original = "manual/a.md:1: 证书\nmanual/a.md:2: 证书\nmanual/a.md:3: 证书"
	if got, err := lib.SearchFiles("manual", query, 3); err != nil || got != original {
		t.Fatalf("files %q, error %v", got, err)
	}
	if got, _, err := lib.SearchReferences("manual", "re:证书|UKey|E42", 3); err != nil || got != original {
		t.Fatalf("regexp %q, error %v", got, err)
	}
}

func TestReferenceAlternativesPreferVisibleReadableLines(t *testing.T) {
	lib, err := NewLibrary(map[string]string{
		"first": strings.Repeat("长", libraryCap) + " E01\n" + strings.Repeat("文", 351) + " E02\n" + strings.Repeat("证书\n", 25),
		"last":  "E01 E02",
	})
	if err != nil {
		t.Fatal(err)
	}
	text, locations, err := lib.SearchReferences("", "证书|E01|E02", 2)
	if err != nil || !strings.Contains(text, "last:1: E01 E02") || !strings.Contains(text, "first:3: 证书") ||
		!slices.Equal(locations, []ReferenceLocation{{"first", 3}, {"last", 1}}) {
		t.Fatalf("visible alternatives %q, locations %v, error %v", text, locations, err)
	}
}

func TestReferenceAlternativesKeepPageLimits(t *testing.T) {
	files := map[string]string{}
	for i, word := range strings.Fields("a b c d e f g h i j") {
		path := strings.Repeat("长", 430) + string('0'+rune(i))
		files[path] = strings.Repeat(word+strings.Repeat("文", 349)+"省略\n", 25)
	}
	lib, err := NewLibrary(files)
	if err != nil {
		t.Fatal(err)
	}
	const query = "a|b|c|d|e|f|g|h|i|j"
	text, locations, err := lib.SearchReferences("", query, 20)
	if err != nil || !utf8.ValidString(text) || utf8.RuneCountInString(text) != libraryCap ||
		strings.Contains(text, "省略") || !strings.Contains(text, "9:1: j") || len(locations) != 8 {
		t.Fatalf("query limits: %d runes, %d positions, error %v", utf8.RuneCountInString(text), len(locations), err)
	}
	for _, location := range locations {
		if location.Start != 1 || !strings.Contains(text, location.Path+":1: ") {
			t.Fatalf("position not in preview: %+v", location)
		}
	}
	for _, bad := range []string{query + "|k", " | ", "re:["} {
		if _, _, err := lib.SearchReferences("", bad, 20); err == nil {
			t.Fatalf("accepted invalid query %q", bad)
		}
	}
}

func TestReferenceLocationsOnlyForVisibleReadableMatches(t *testing.T) {
	files := map[string]string{
		"manual/登录.md":       "说明\n登录异常，另见 fake.md:97: 例子\n登录失败",
		"manual/登录入口.md":     "只有文件名匹配",
		"manual-extra/登录.md": "登录",
		"empty.md":           "",
		"oversize":           strings.Repeat("X", libraryCap) + "\nX",
		"range":              strings.Repeat("ok\n", 100000) + "late",
	}
	for i := range 10 {
		files["many/"+string('a'+rune(i))] = "match"
	}
	lib, err := NewLibrary(files)
	if err != nil {
		t.Fatal(err)
	}
	check := func(scope, query string, limit int, expected ...ReferenceLocation) {
		t.Helper()
		text, locations, err := lib.SearchReferences(scope, query, limit)
		if err != nil || !slices.Equal(locations, expected) {
			t.Fatalf("%s %q: locations %v, want %v, error %v", scope, query, locations, expected, err)
		}
		for _, location := range locations {
			page, err := lib.ReadReference(location.Path, location.Start, 120)
			if err != nil || page.Text == "" || !strings.Contains(text, location.Path) {
				t.Fatalf("unusable location %+v: %v", location, err)
			}
		}
	}
	check("./manual", "登录", 20, ReferenceLocation{"manual/登录.md", 2}, ReferenceLocation{"manual/登录入口.md", 1})
	check("manual", "登录", 1, ReferenceLocation{"manual/登录.md", 1})
	check("manual", "无匹配", 20)
	check("", "empty.md", 20)
	check("range", "late", 20)
	check("oversize", "X", 20, ReferenceLocation{"oversize", 2})
	text, locations, err := lib.SearchReferences("many", "match", 20)
	if err != nil || len(locations) != 8 || !strings.Contains(text, "many/j:1: match") {
		t.Fatalf("unexpected caps: %q, %v, %v", text, locations, err)
	}
}

func TestLibraryReadsSnapshotOnly(t *testing.T) {
	files := map[string]string{
		"00/登录.md":                   "# 登录\r\n\r\n错误 E401，查看 access.log。\r末行\n",
		"00/说明/索引.md":                "登录入口",
		"00-extra/登录.md":             "错误 E401",
		".agents/skills/例子/SKILL.md": "纯文本\nname: 示例",
	}
	lib, err := NewLibrary(files)
	if err != nil {
		t.Fatal(err)
	}
	clear(files)
	check := func(want string) func(string, error) {
		return func(got string, err error) {
			t.Helper()
			if err != nil || got != want {
				t.Fatalf("got %q, %v, want %q", got, err, want)
			}
		}
	}
	check(".agents\n00\n00-extra")(lib.ListFiles(".", 100))
	check(".agents")(lib.ListFiles("", 1))
	check("登录.md\n说明")(lib.ListFiles("./00/", 10))
	check("")(lib.ListFiles("missing", 10))
	check("2 name: 示例")(lib.ReadFile(".agents/skills/例子/SKILL.md", 2, 1))
	check("2 \n3 错误 E401，查看 access.log。\n4 末行")(lib.ReadFile("00/登录.md", 2, 50))
	check("")(lib.ReadFile("00/登录.md", 5, 5))
	check("00/登录.md\n00/登录.md:1: # 登录\n00/说明/索引.md:1: 登录入口")(lib.SearchFiles("00", "登录", 30))
	check("00/登录.md:3: 错误 E401，查看 access.log。")(lib.SearchFiles("00/登录.md", " e401 | access.LOG | 无关词", 30))
	check("00/登录.md:3: 错误 E401，查看 access.log。")(lib.SearchFiles("00", "re:^错误 e[0-9]{3}", 30))
	check("00-extra/登录.md")(lib.SearchFiles("", "登录", 1))
	check("")(lib.SearchFiles("", "E4.*", 30))
	check("")(lib.SearchFiles("00/登", "登录", 30))
	for _, phrase := range []string{" 错误 E401，查看 access.log。 ", "登录\r\n\r\n错误", "登录入口"} {
		if !lib.Contains(phrase) {
			t.Errorf("missing original phrase %q", phrase)
		}
	}
	for _, phrase := range []string{"", " \n", "登录.md", "错误 e401", "3 错误", "末行\n登录入口", "登录错误"} {
		if lib.Contains(phrase) {
			t.Errorf("not original text: %q", phrase)
		}
	}
}

func TestLibraryRejectsInvalidPathsAndArguments(t *testing.T) {
	lib, err := NewLibrary(map[string]string{"safe.md": "safe"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/safe.md", "../safe.md", "a/../safe.md", "a/..", "C:/safe.md", `a\safe.md`, "a\x00b", "a\nb", "\xff", strings.Repeat("长", 513)} {
		_, create := NewLibrary(map[string]string{p: "file"})
		_, list := lib.ListFiles(p, 1)
		_, search := lib.SearchFiles(p, "safe", 1)
		_, read := lib.ReadFile(p, 1, 1)
		if create == nil || list == nil || search == nil || read == nil {
			t.Errorf("unsafe path %q", p)
		}
	}
	for _, files := range []map[string]string{
		{"": "empty"}, {".": "root"}, {"a/./b": "alias"}, {"a": "", "a/b": ""},
		{"binary": "x\x00y"}, {"broken": "\xff"},
	} {
		if _, err := NewLibrary(files); err == nil {
			t.Errorf("accepted invalid snapshot %v", files)
		}
	}
	if _, err := lib.ReadFile("not-in-snapshot", 1, 1); err == nil {
		t.Fatal("read missing file")
	}
	for _, n := range []int{0, -1, 100001} {
		_, list := lib.ListFiles("", n)
		_, search := lib.SearchFiles("", "safe", n)
		_, read := lib.ReadFile("safe.md", 1, n)
		_, start := lib.ReadFile("safe.md", n, 1)
		if list == nil || search == nil || read == nil || start == nil {
			t.Errorf("accepted invalid parameter %d", n)
		}
	}
	for _, query := range []string{"", " | | ", "a\nb", "\xff", strings.Repeat("a|", 11), strings.Repeat("甲", 513), "re:", "re:[", "re:(?=foo)", "re:.{1000}x"} {
		if _, err := lib.SearchFiles("", query, 10); err == nil {
			t.Errorf("accepted invalid query %q", query)
		}
	}
}

func TestLibraryCompleteLines(t *testing.T) {
	full := strings.Repeat("甲", libraryCap-len("1 "))
	pad := strings.Repeat("乙", libraryCap-len("1 \n2 ")-1)
	lib, err := NewLibrary(map[string]string{
		"exact":     full + "\n下一行",
		"partial":   pad + "\n甲乙",
		"oversized": full + "乙",
		"prefix":    strings.TrimSuffix(full, "甲") + "\n乙",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		start int
		want  string
	}{
		{"exact", 1, "1 " + full},
		{"partial", 1, "1 " + pad},
		{"partial", 2, "2 甲乙"},
		{"prefix", 1, "1 " + strings.TrimSuffix(full, "甲")},
	} {
		got, err := lib.ReadCompleteLines(tc.name, tc.start, 10)
		if err != nil || got != tc.want {
			t.Errorf("%s:%d got %d runes, want %d, error %v", tc.name, tc.start, utf8.RuneCountInString(got), utf8.RuneCountInString(tc.want), err)
		}
	}
	if got, err := lib.ReadCompleteLines("oversized", 1, 1); err == nil || got != "" {
		t.Error("a partial first line cannot be evidence")
	}
}

func TestLibraryBounds(t *testing.T) {
	files := map[string]string{
		"many": strings.Repeat("甲\n", 300),
		"long": strings.Repeat(strings.Repeat("乙", 14000)+"\n", 80),
	}
	for i := range 100 {
		files["dir/"+strings.Repeat("名", 160)+string('一'+rune(i))] = ""
	}
	lib, err := NewLibrary(files)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := lib.ReadFile("many", 1, 100000)
	if err != nil || strings.Count(lines, "\n") != 199 || !strings.HasSuffix(lines, "200 甲") {
		t.Fatalf("read cap: %v", err)
	}
	hits, err := lib.SearchFiles("many", "甲", 100000)
	if err != nil || strings.Count(hits, "\n") != 69 || !strings.HasSuffix(hits, "many:70: 甲") {
		t.Fatalf("search cap: %v", err)
	}
	hits, err = lib.SearchFiles("long", "乙", 1)
	if err != nil || hits != "long:1: "+strings.Repeat("乙", 350) {
		t.Fatalf("unexpected preview size: %d, %v", len(hits), err)
	}
	check := func(got string, err error) {
		t.Helper()
		if err != nil || !utf8.ValidString(got) || utf8.RuneCountInString(got) != 12000 {
			t.Fatalf("response cap: %d, %v", utf8.RuneCountInString(got), err)
		}
	}
	check(lib.ReadFile("long", 1, 120))
	check(lib.SearchFiles("long", "乙", 100))
	check(lib.ListFiles("dir", 100000))
}
