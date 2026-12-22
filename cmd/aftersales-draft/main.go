// Command aftersales-draft reads a self-contained offline WeKnora SQLite
// snapshot and emits a redacted, unapproved retrieval.Binding to stdout.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

const usage = "Usage: aftersales-draft -db <offline.sqlite> -tenant <id> -kb <id>"

// These native identifiers must keep their exact values for source mapping.
// Reject unexpected formats rather than silently rewriting two IDs to one.
var nativeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,36}$`)

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aftersales-draft", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dbFile := flags.String("db", "", "existing offline SQLite file")
	tenant := flags.Uint64("tenant", 0, "tenant ID")
	kb := flags.String("kb", "", "knowledge base ID")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stderr, usage)
		return 0
	} else if err != nil || flags.NArg() != 0 || *dbFile == "" || *tenant == 0 || !nativeID.MatchString(*kb) {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	db, err := publication.OpenReadOnly(*dbFile)
	if err != nil {
		fmt.Fprintln(stderr, "无法只读打开数据库，请指定已有的独立 SQLite 离线副本。")
		return 1
	}
	conn, err := db.DB()
	if err != nil {
		fmt.Fprintln(stderr, "数据库不可用。")
		return 1
	}
	defer conn.Close()
	draft, err := retrieval.ReadDraft(ctx, db, *tenant, *kb)
	if err != nil || !redact(&draft) {
		fmt.Fprintln(stderr, "导出失败，请检查租户、知识库、数据库结构和资料元数据。")
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(draft); err != nil {
		fmt.Fprintln(stderr, "写入输出失败。")
		return 1
	}
	fmt.Fprintln(stderr, "仅供审核。请人工复核脱敏结果、版本范围、来源与 FAQ 反例后再逐条批准。")
	return 0
}

func redact(b *retrieval.Binding) bool {
	for i := range b.Items {
		item := &b.Items[i]
		if !nativeID.MatchString(item.ID) || (item.DocumentID != "" && !nativeID.MatchString(item.DocumentID)) {
			return false
		}
		item.Title = privacy.Text(item.Title)
		item.Content = privacy.Text(item.Content)
		for _, values := range [][]string{item.Aliases, item.Negatives} {
			for j := range values {
				values[j] = privacy.Text(values[j])
			}
		}
	}
	return true
}
