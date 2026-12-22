package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"gorm.io/gorm"
)

var errPreview = errors.New("rollback preview transaction")
var planID = regexp.MustCompile("^[0-9a-f]{64}$")

func (o options) controlled() bool { return o.restoreCommit != "" || o.resumeMain }

func (o options) validateRestore() error {
	if !o.controlled() && o.approvePlan == "" {
		return nil
	}
	if (o.restoreCommit != "") == o.resumeMain || !o.publishFull || !fullCommit.MatchString(o.expectedCommit) ||
		(o.restoreCommit != "" && (!fullCommit.MatchString(o.restoreCommit) || o.restoreCommit == o.expectedCommit)) ||
		(o.approvePlan != "" && !planID.MatchString(o.approvePlan)) || o.template != "" || o.refreshLinks ||
		o.bindIssues || o.listSources || o.listVersions || len(o.refresh) > 0 {
		return errors.New("请选择 -restore-commit 或 -resume-main，须同时指定 -publish-full 和完整 -expected-commit，可选 -approve-plan")
	}
	return nil
}

func (o options) checkRelease(tx *gorm.DB, p catalog.Product, last publication.GitRelease) error {
	if o.resumeMain && !last.Pinned {
		return errors.New("当前未处于回退状态")
	}
	if last.ID == 0 || !o.resumeMain && last.CommitSHA != o.expectedCommit {
		return errors.New("当前 main 缺少对应的成功发布记录")
	}
	live, err := publication.GitReview(tx, o.tenant, p, o.kb, last.CommitSHA, last.Pinned)
	if err != nil {
		return err
	}
	// An unrelated manual review can increment the sheet revision during
	// a hold. Only allow a fresh resume when every Git grant is unchanged.
	if live.Source != last.Source || live.Approval != last.Approval || live.Revision < last.Revision ||
		!o.resumeMain && live.Revision != last.Revision {
		return errors.New("当前资料、绑定或审核已变化，请先核对全文发布")
	}
	return nil
}

// New chunk IDs, timestamps and the new approval hashes are generated during
// import. Bind approval to the actual source and scopes, not those random IDs.
// Both preview and apply run the normal importer and validate the live engine.
func (o options) reviewPlan(tx *gorm.DB, p catalog.Product, last, next publication.GitRelease) (string, error) {
	if next.Pinned {
		target, err := publication.ReadGitRelease(tx, o.tenant, o.kb, next.CommitSHA)
		if err != nil {
			return "", err
		}
		if target.ID == 0 || target.Source != next.Source {
			return "", errors.New("目标缺少同绑定、原文和适用范围的成功发布记录")
		}
	}
	body, err := json.Marshal([]any{o.expectedCommit, p, last, next.CommitSHA, next.Source, next.Pinned, next.Revision})
	if err != nil {
		return "", err
	}
	plan := fmt.Sprintf("%x", sha256.Sum256(body))
	if o.approvePlan != "" && o.approvePlan != plan {
		return "", errors.New("预览与当前资料、审批或产品配置不符，请重新预览")
	}
	return plan, nil
}
