package catalog

import (
	"encoding/json"
	"encoding/xml"
	"regexp"
	"slices"
	"strings"
)

// Only bind an explicit version immediately attached to a recognized name
// or a concrete reply to a version question. Do not route by substring,
// infer a build from a menu, or promote a planned upgrade to current.
var versionPhrase = regexp.MustCompile(`(?i)^[\s,，、:：]*(主机|备机)?[\s]*(?:的|是|为)?[\s]*(升级前|原来|之前|当前|现在|现场|目标|计划升级到|计划升到|拟升级到|升级到|升级后)?[\s]*(?:版本号?|版)?[\s:：]*(?:是|为)?[\s]*v?([0-9]+(?:\.[0-9]+){0,5}\.(?:[0-9]+|x))`)
var parenthesizedVersion = regexp.MustCompile(`(?i)^\s*[（(]\s*(?:版本号?|版)?\s*[:：]?\s*(?:是|为)?\s*v?([0-9]+(?:\.[0-9]+){0,5}\.(?:[0-9]+|x))\s*[）)]`)

func asciiWord(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
}

var prefixRole = regexp.MustCompile(`(目标|计划升级到|计划升到|拟升级到|升级到|升级前|原来|之前)\s*$`)
var buildPhrase = regexp.MustCompile(`(?i)^\s*(?:构建号?|build)\s*[:：]?\s*([a-z0-9][a-z0-9._+-]*)`)

// A transition following a product name has two different roles. Anchor
// the whole expression to avoid treating package filenames as observations.
const releaseNumber = `[vV]?(\d+(?:\.\d+){1,6})`

// A shared release is a single scope for a joint question. Require an
// explicit statement about both devices, with no second competing version.
var devicePair = regexp.MustCompile(`^\s*(?:现场有?|客户现场|目前|这|我有)?\s*(?:两|2)\s*台\s*$`)
var sharedRelease = regexp.MustCompile(`^\s*(?:网关|设备)?\s*(?:当前)?(?:版本号?)?\s*(?:都是|均为|均是|都为)\s*(?:版本号?)?\s*` + releaseNumber + `\s*(?:$|[，,。；;])`)
var anotherRelease = regexp.MustCompile(releaseNumber)

var transition = regexp.MustCompile(`^\s*(?:网关)?\s*(已经?|计划|准备|拟|打算|将)?\s*(?:从|由)?\s*` + releaseNumber +
	`\s*(?:版本)?\s*(已经?)?升级?(?:至|到)\s*` + releaseNumber + `\s*(?:版本)?\s*(成功后?|完成后?|之后|后)?`)
var hypothetical = regexp.MustCompile(`(?:如果|若|假如|假设|计划|准备|拟|打算|将)\s*$`)
var upgradeQuestion = regexp.MustCompile(`^[\s，,]*(?:是否|能否|会不会|需要|能不能|可否|如何|怎么)`)
var unconfirmedUpgrade = regexp.MustCompile(`^[\s，,]*(?:了?[吗么？?]|失败|未成功|未完成|没成功|没完成)`)

var logClause = regexp.MustCompile(`[^，,。；;\n]+`)
var logExample = regexp.MustCompile(`^(?:日志对照样例来自(.+)|日志中的(.+)只是对照环境)$`)
var logExampleVersion = regexp.MustCompile(`[ \t]+` + releaseNumber + `$`)
var configExample = regexp.MustCompile(`(?m)(?:^|[，,。；;？！?!])([ \t]*(?:附上?|贴上?)?(?:一段|一个)?配置(?:样例|示例)[ \t]*[:：]\s*)[{\[<]`)

// WithoutConfigExamples omits one complete structured value per explicit
// example label when matching intent. Keep the original text for diagnosis.
func WithoutConfigExamples(text string) string {
	return mapConfigExamples(text, func(_, _ string) string { return "" })
}

// ExampleOnly returns products named solely in a structured sample or an
// explicit log comparison. Keep the original message available for analysis.
// An observed device takes precedence over a single group default.
func ExampleOnly(products []Product, text string, site Observations, defaults []string) []string {
	var samples []string
	text = mapConfigExamples(text, func(_, value string) string {
		samples = append(samples, value)
		return ""
	})
	if strings.Contains(text, "对照") {
		for _, clause := range logClause.FindAllString(text, -1) {
			if m := logExample.FindStringSubmatch(strings.TrimSpace(clause)); m != nil {
				samples = append(samples, m[1]+m[2])
			}
		}
	}
	if len(samples) == 0 {
		return nil
	}
	var ids []string
	for _, o := range observe(products, strings.Join(samples, "\n"), "", 0, true) {
		if len(site) == 0 && len(defaults) == 1 && defaults[0] == o.ProductID ||
			slices.ContainsFunc(site, func(s Observation) bool { return s.ProductID == o.ProductID }) ||
			slices.Contains(ids, o.ProductID) {
			continue
		}
		ids = append(ids, o.ProductID)
	}
	return ids
}

// RedactMessage keeps the boundary of a pasted example when redaction
// removes the quotes or delimiters of a field. In that case retain the
// visible text as a quoted sample. Redact the entire message as usual too.
func RedactMessage(text string, redact func(string) string) string {
	return redact(mapConfigExamples(text, func(label, value string) string {
		clean := redact(value)
		if clean != value && WithoutConfigExamples(label+clean) != "" {
			quoted, _ := json.Marshal([]string{clean})
			return label + string(quoted)
		}
		return label + value
	}))
}

func mapConfigExamples(text string, replace func(label, value string) string) string {
	if !strings.Contains(text, "配置") {
		return text
	}
	var out strings.Builder
	last := 0
	for _, label := range configExample.FindAllStringSubmatchIndex(text, -1) {
		// A second label may itself be a string in the first sample.
		// Only the decoder can identify the end of that value.
		if label[2] < last {
			continue
		}
		start := label[1] - 1
		r := strings.NewReader(text[start:])
		var size int64
		if text[start] == '<' {
			d := xml.NewDecoder(r)
			// Decode alone would scan past a comment and consume a later report.
			tok, err := d.Token()
			if _, ok := tok.(xml.StartElement); err != nil || !ok || d.Skip() != nil {
				continue
			}
			size = d.InputOffset()
		} else {
			d := json.NewDecoder(r)
			if d.Decode(&json.RawMessage{}) != nil {
				continue
			}
			size = d.InputOffset()
		}
		out.WriteString(text[last:label[2]])
		last = start + int(size)
		out.WriteString(replace(text[label[2]:start], text[start:last]))
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

// WithoutLogExamples excludes examples from product and version matching.
// Keep any later mention and the original user message.
func WithoutLogExamples(text string, names []string) string {
	text = WithoutConfigExamples(text)
	if !strings.Contains(text, "对照") {
		return text
	}
	return logClause.ReplaceAllStringFunc(text, func(clause string) string {
		match := logExample.FindStringSubmatch(strings.TrimSpace(clause))
		if match == nil {
			return clause
		}
		label := strings.TrimSpace(match[1] + match[2])
		base := logExampleVersion.ReplaceAllString(label, "")
		for _, name := range names {
			if name != "" && (strings.EqualFold(label, name) || strings.EqualFold(base, name)) {
				return ""
			}
		}
		return clause
	})
}

func observedRole(phrase string) string {
	switch phrase {
	case "升级前", "原来", "之前":
		return "previous"
	case "目标", "计划升级到", "计划升到", "拟升级到", "升级到":
		return "target"
	default:
		return "current"
	}
}

func Observe(products []Product, text, src string, at int64) Observations {
	return observe(products, text, src, at, false)
}

// A bare CA label is not a confirmed device, but can still make the
// owner of a ticket ambiguous. Reuse the normal alias and word boundaries.
func NamesOtherProduct(products []Product, text, id string) bool {
	return slices.ContainsFunc(observe(products, text, "", 0, true), func(o Observation) bool {
		return o.ProductID != id
	})
}

func observe(products []Product, text, src string, at int64, includeBareCA bool) Observations {
	aliases := map[string]string{}
	var names []string
	for _, p := range products {
		if !p.Enabled {
			continue
		}
		for _, raw := range append([]string{p.ID, p.Name}, p.Aliases...) {
			name := strings.ToLower(strings.TrimSpace(raw))
			if name == "" {
				continue
			}
			if old, ok := aliases[name]; ok {
				if old != p.ID {
					aliases[name] = ""
				}
			} else {
				names = append(names, name)
				aliases[name] = p.ID
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	text = WithoutLogExamples(text, names)
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for i, n := range names {
		names[i] = regexp.QuoteMeta(n)
	}
	tokens := regexp.MustCompile("(?i)"+strings.Join(names, "|")).FindAllStringIndex(text, -1)
	var out, mentions Observations
	for i, pos := range tokens {
		a, b := pos[0], pos[1]
		name := strings.ToLower(text[a:b])
		id := aliases[name]
		if id == "" || a > 0 && asciiWord(text[a-1]) && asciiWord(text[a]) || b < len(text) && asciiWord(text[b]) && asciiWord(text[b-1]) {
			continue
		}
		tail := text[b:]
		if i+1 < len(tokens) {
			tail = text[b:tokens[i+1][0]]
		}
		found := false
		ref := id + "-1"
		if len(tokens) == 1 && devicePair.MatchString(text[:a]) {
			if pair := sharedRelease.FindStringSubmatch(tail); pair != nil && !anotherRelease.MatchString(tail[len(pair[0]):]) {
				out = append(out, Observation{ProductID: id, ObjectRef: ref, Version: pair[1], Role: "current", Source: src, At: at})
				continue
			}
		}
		if change := transition.FindStringSubmatch(tail); change != nil {
			rest := tail[len(change[0]):]
			if rest == "" || !asciiWord(rest[0]) && !strings.ContainsRune(".-+", rune(rest[0])) {
				before, after := "current", "target"
				if hypothetical.MatchString(text[:a]) {
					before = ""
				} else if !unconfirmedUpgrade.MatchString(rest) {
					// “已” may precede the starting version or the upgrade verb.
					declared := strings.HasPrefix(change[1], "已") || change[3] != ""
					planned := change[1] != "" && !strings.HasPrefix(change[1], "已")
					if !planned && (declared || change[5] != "" && !upgradeQuestion.MatchString(rest)) {
						before, after = "previous", "current"
					}
				}
				if before != "" {
					out = append(out, Observation{ProductID: id, ObjectRef: ref, Version: change[2], Role: before, Source: src, At: at})
				}
				out = append(out, Observation{ProductID: id, ObjectRef: ref, Version: change[4], Role: after, Source: src, At: at})
				found, tail = true, rest
			} else {
				// An unrecognized destination (e.g. a patch package) must
				// not turn the starting version into the current release.
				tail = ""
			}
		}
		for {
			parts := versionPhrase.FindStringSubmatch(tail)
			if parts == nil && !found {
				if wrapped := parenthesizedVersion.FindStringSubmatch(tail); wrapped != nil {
					parts = []string{wrapped[0], "", "", wrapped[1]}
				}
			}
			if parts == nil {
				break
			}
			tail = tail[len(parts[0]):]
			if tail != "" && (asciiWord(tail[0]) || strings.ContainsRune(".-+", rune(tail[0]))) {
				break
			}
			role := observedRole(parts[2])
			if !found && parts[2] == "" {
				if prefix := prefixRole.FindStringSubmatch(text[:a]); prefix != nil {
					role = observedRole(prefix[1])
				}
			}
			switch parts[1] {
			case "主机":
				ref = id + "-1"
			case "备机":
				ref = id + "-2"
			}
			var build string
			if match := buildPhrase.FindStringSubmatch(tail); match != nil {
				build = match[1]
				tail = tail[len(match[0]):]
			}
			// A default object reference alone does not identify a primary.
			out = append(out, Observation{ProductID: id, ObjectRef: ref, Node: parts[1], Version: strings.ToLower(parts[3]), Build: build, Role: role, Source: src, At: at})
			found = true
		}
		if !found && (id != "ca" || includeBareCA) {
			if strings.HasPrefix(strings.TrimLeft(tail, " \t\r\n,，、:："), "备机") {
				ref = id + "-2"
			}
			mentions = append(mentions, Observation{ProductID: id, ObjectRef: ref, Role: "current", Source: src, At: at})
		}
	}
	// A product name in a package filename is only a fallback. Merge bare
	// mentions last so they cannot conflict with an explicit device version.
	return out.Merge(mentions)
}

// Accept only an explicit edit of a single known product and role. Never
// infer which of several devices the user meant or replay the old prompt.
var correction = regexp.MustCompile(`^(?:刚才\s*)?(.+?)\s*(目标|现场|当前|升级前)(?:版本号?|版)?\s*(?:说错了[，,]?\s*是|更正为|改为|改成)\s*[vV]?([0-9]+(?:\.[0-9]+){0,4}\.(?:[0-9]+|[xX]))[。.]?$`)

func (site Observations) Correct(products []Product, text, src string, at int64) (Observations, bool) {
	parts := correction.FindStringSubmatch(strings.TrimSpace(text))
	if parts == nil {
		return nil, false
	}
	name := strings.TrimSpace(parts[1])
	var id string
	for _, p := range products {
		if !p.Enabled {
			continue
		}
		for _, alias := range append([]string{p.ID, p.Name}, p.Aliases...) {
			if strings.EqualFold(name, alias) {
				if id != "" && id != p.ID {
					return nil, false
				}
				id = p.ID
			}
		}
	}
	role := observedRole(parts[2])
	old, err := site.Resolve(Selection{ProductID: id, Role: role})
	if err != nil || old.Source == "" || at <= old.At {
		return nil, false
	}
	update := Observation{ProductID: id, Role: role, ObjectRef: old.ObjectRef, Node: old.Node, Source: src, At: at, Version: strings.ToLower(parts[3])}
	return site.Merge(Observations{update}), true
}

// Merge never lets an older correction or a different role replace a newer
// observation. Keep simultaneous conflicting values ambiguous.
func (site Observations) Merge(additions Observations) Observations {
	result := slices.Clone(site)
	for _, o := range additions {
		handled := false
		for i, old := range result {
			if o.ProductID != old.ProductID || o.ObjectRef != old.ObjectRef || Role(o.Role) != Role(old.Role) {
				continue
			}
			if o.At > old.At && o.Version != "" {
				result[i] = o
			}
			same := o.Version == old.Version && o.Build == old.Build && o.Model == old.Model && o.Branch == old.Branch
			if o.At != old.At || same || o.Version == "" {
				handled = true
				break
			}
		}
		if !handled {
			result = append(result, o)
		}
	}
	return result
}
