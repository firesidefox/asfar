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
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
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
	db, err := openReadOnly(*dbFile)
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

func openReadOnly(path string) (*gorm.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(abs)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return nil, errors.New("expected an existing nonempty SQLite file")
	}
	// SQLite immutable mode never creates lock files, ignores WAL recovery
	// and assumes a frozen file. Do not accept a copy with pending journals.
	for _, suffix := range []string{"-wal", "-journal"} {
		if _, err := os.Stat(abs + suffix); !os.IsNotExist(err) {
			return nil, errors.New("expected a standalone database snapshot")
		}
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&immutable=1&_query_only=1"}
	return gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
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
