package aftersales

import (
	"regexp"
	"strings"
)

// Keep questions and conditional clauses attached to the instruction.
func operationBoundary(r rune) bool { return strings.ContainsRune("。！!\n", r) }

var (
	operationCaution = regexp.MustCompile(`^(?:请|也)?(?:暂时|暂|先)?(?:不要|不得|不应|无需|不用|不需要|不必|避免|禁止|严禁|不建议|切勿|勿)(?:先|直接|主动|随意|盲目|为此)?`)
	operationCheck   = regexp.MustCompile(`^(?:请)?(?:先)?(?:核对|检查|查看|记录|确认)(?:(?:上次|最近|此前)?(?:重启|停机|停服)(?:的)?(?:日志|时间|记录|原因|次数)|[\p{Han}]{1,12}是否已禁用)$`)
	operationWrap    = regexp.MustCompile(`([，,：:；;])[ \t]*\r?\n[ \t]*`)
	operationComma   = regexp.MustCompile(`[ \t]*[,，][ \t]*请?`)
)

func disruptiveOperation(op string) bool {
	switch op {
	case "重启", "停机", "停服", "删除", "清空", "禁用", "重置", "卸载", "格式化", "降级", "恢复出厂":
		return true
	}
	return false
}

// A warning may enumerate actions. A second instruction or a shell command
// in the same clause must not inherit the exemption.
func onlyOperationWarnings(clause string) bool {
	prefix := operationCaution.FindString(clause)
	if prefix == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(clause[len(prefix):], func(r rune) bool { return strings.ContainsRune("、或和", r) }) {
		ops := riskyOperation.FindAllString(part, 2)
		if len(ops) != 1 || !disruptiveOperation(ops[0]) || !strings.HasPrefix(part, ops[0]) {
			return false
		}
	}
	return true
}

func operationInstruction(step string) string {
	return operationComma.ReplaceAllString(strings.TrimPrefix(manualSentence(step), "请"), "，")
}

// A verb in a prohibition or a maintenance note for a different device
// cannot authorize an action. Preserve the object and prerequisite clauses.
// Unrelated prose and list formatting need not reproduce the source.
func unsupportedOperation(actions, reviewed string) string {
	if !riskyOperation.MatchString(actions) {
		return ""
	}
	sources := make(map[string]bool)
	for _, line := range strings.FieldsFunc(operationWrap.ReplaceAllString(reviewed, "$1"), operationBoundary) {
		sources[operationInstruction(line)] = true
	}
	for _, sentence := range strings.FieldsFunc(operationWrap.ReplaceAllString(actions, "$1"), operationBoundary) {
		step := manualSentence(sentence)
		for _, part := range probeClause.FindAllString(step, -1) {
			clause := strings.TrimSpace(part)
			ops := riskyOperation.FindAllString(clause, -1)
			if len(ops) == 0 || onlyOperationWarnings(clause) {
				continue
			}
			for _, op := range ops {
				if !strings.Contains(reviewed, op) {
					return op
				}
				if disruptiveOperation(op) && !(len(ops) == 1 && operationCheck.MatchString(clause)) && !sources[operationInstruction(sentence)] {
					return op
				}
			}
		}
	}
	return ""
}
