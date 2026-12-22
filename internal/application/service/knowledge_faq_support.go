package service

import (
	"context"
	"fmt"
	"slices"

	werrors "github.com/firesidefox/asfar/internal/errors"
	"github.com/firesidefox/asfar/internal/types"
)

// Internal execution mode only. The public API still accepts append and replace.
const faqInsertOnly = "insert_only"

// The native batch payload carries no version scope. For product-bound FAQ
// libraries only, require distinct questions for different versions instead
// of treating a question match as permission to overwrite a reviewed answer.
// The returned set names original input rows to retain without a write. A
// nil set means this KB uses native imports, including destructive replace.
func (s *knowledgeService) checkSupportFAQImport(ctx context.Context, tenant uint64, kbID, mode string, entries []types.FAQEntryPayload) (map[int]bool, error) {
	source, ok := s.chunkRepo.(interface {
		SupportFAQSnapshot(context.Context, uint64, string) ([]types.Chunk, bool, error)
	})
	if !ok {
		return nil, nil
	}
	rows, bound, err := source.SupportFAQSnapshot(ctx, tenant, kbID)
	if err != nil || !bound {
		return nil, err
	}

	type original struct {
		*types.FAQChunkMetadata
		enabled bool
	}
	existing := map[string]original{}
	retained := map[int]bool{}
	for i := range rows {
		meta, err := rows[i].FAQMetadata()
		if err != nil || meta == nil {
			return nil, werrors.NewConflictError("售后 FAQ 原条目无法核对，请先检查原资料")
		}
		if meta.AnswerStrategy == "" {
			meta.AnswerStrategy = types.AnswerStrategyAll
		}
		for _, q := range append([]string{meta.StandardQuestion}, meta.SimilarQuestions...) {
			key := types.NormalizeQuestion(q)
			if other, ok := existing[key]; ok && other.FAQChunkMetadata != meta {
				return nil, werrors.NewConflictError("售后 FAQ 已有重复问法，请先按版本拆分并复核适用范围")
			}
			existing[key] = original{meta, rows[i].IsEnabled}
		}
	}
	seen := map[string]int{}
	for i := range entries {
		meta, err := sanitizeFAQEntryPayload(&entries[i])
		if err != nil {
			return nil, err
		}
		for _, q := range append([]string{meta.StandardQuestion}, meta.SimilarQuestions...) {
			key := types.NormalizeQuestion(q)
			if prior := seen[key]; prior != 0 && prior != i+1 {
				return nil, werrors.NewConflictError(fmt.Sprintf("售后 FAQ 第 %d 条与第 %d 条问法重复，请给标准问和相似问加版本限定后重新送审", i+1, prior))
			}
			seen[key] = i + 1
			if old, ok := existing[key]; ok {
				if old.StandardQuestion != meta.StandardQuestion || !slices.Equal(old.Answers, meta.Answers) ||
					!slices.Equal(old.SimilarQuestions, meta.SimilarQuestions) || !slices.Equal(old.NegativeQuestions, meta.NegativeQuestions) ||
					old.AnswerStrategy != meta.AnswerStrategy ||
					(entries[i].IsEnabled != nil && *entries[i].IsEnabled != old.enabled) {
					return nil, werrors.NewConflictError(fmt.Sprintf("售后 FAQ 第 %d 条与原标准问或相似问冲突，未覆盖原答案。请加版本限定并复核适用范围", i+1))
				}
				retained[i] = true
			}
		}
	}
	if mode == types.FAQBatchModeReplace && len(retained) != len(rows) {
		return nil, werrors.NewConflictError("替换会删除原售后 FAQ，请保留原条目并按版本区分新问法，或改用追加")
	}
	return retained, nil
}
