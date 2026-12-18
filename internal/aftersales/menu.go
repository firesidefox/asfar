package aftersales

import (
	"regexp"
	"strings"
)

var (
	menuStatement = regexp.MustCompile(`^(?:(系统管理员|sys)的)?(?:标准)?(?:入口|菜单路径|路径)(?:是|为)([\p{Han}A-Za-z0-9_-]+(?:→[\p{Han}A-Za-z0-9_-]+)+)$`)
	menuLead      = regexp.MustCompile(`^(?:(系统管理员|sys)的?)?(?:进入|(?:标准)?(?:入口|菜单路径|路径)(?:是|为|[:：])?)?$`)
	menuTail      = regexp.MustCompile(`^(?:（/[A-Za-z0-9_./-]+）)?(?:(?:核对|查看)[\p{Han}A-Za-z0-9]{1,24}|及[\p{Han}]{1,24}入口)?$`)
	menuQualifier = regexp.MustCompile(`不|未|没|无|非|否|禁|勿|错误|仅|若|如果|条件|关闭|隐藏|停用|移除|取消|废弃`)
)

// Only the introductory words may differ. Require one complete quoted
// path in a single affirmative sentence or table cell. Never splice levels
// or remove text from the draft to manufacture a match.
func verifiedMenuSentence(part string, passages []string) bool {
	match := menuStatement.FindStringSubmatch(part)
	if match == nil {
		return false
	}
	path := match[2]
	quoted := []string{"「" + path + "」", "“" + path + "”"}
	found := false
	for _, passage := range passages {
		text := strings.ReplaceAll(strings.ReplaceAll(inlineText(passage), " ", ""), "->", "→")
		for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '。' || r == '\n' }) {
			if !strings.Contains(line, path) {
				continue
			}
			if menuQualifier.MatchString(line) || strings.Count(line, "→") != strings.Count(path, "→") {
				return false
			}
			for _, cell := range strings.Split(line, "|") {
				for _, q := range quoted {
					before, after, ok := strings.Cut(cell, q)
					if !ok {
						continue
					}
					lead := menuLead.FindStringSubmatch(before)
					if lead == nil || match[1] != "" && lead[1] == "" || !menuTail.MatchString(after) {
						return false
					}
					found = true
				}
			}
		}
	}
	return found
}
