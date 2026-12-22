package aftersales

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"

	"gorm.io/gorm"
)

type execution struct{ cancel context.CancelFunc }

// head selects at most one turn for this binding, excluding conversations
// waiting for an earlier question's execution or first delivery outcome.
func (s *Service) head(tx *gorm.DB) *gorm.DB {
	b := s.cfg.Binding
	if s.cfg.OnlyChatID != "" {
		tx = tx.Where("chat_id=?", s.cfg.OnlyChatID)
	}
	return tx.Model(&turn{}).Where(
		"tenant_id=? AND channel_id=? AND binding_revision=? AND bot_identity=?",
		b.TenantID, b.ChannelID, b.Revision, "dingtalk:"+b.BotID).
		Where(`kind='question' AND (status='queued' OR (status='running' AND lease_until<=?))
        AND NOT EXISTS (SELECT 1 FROM support_turns AS prev
          WHERE prev.state_id=support_turns.state_id AND prev.seq<support_turns.seq
            AND prev.session_epoch=support_turns.session_epoch
            AND prev.binding_revision=support_turns.binding_revision
            AND prev.kind='question' AND prev.status IN ('queued','running','committed'))`, s.now())
}

func (s *Service) claim(ctx context.Context) (turn, conversation, error) {
	var t turn
	var prior conversation
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, false); err != nil {
			return err
		}
		if err := s.head(tx).Order("created_ms,seq,id").Take(&t).Error; err != nil {
			return err
		}
		var st session
		if err := lock(tx).Where("id=? AND session_epoch=? AND agent_id=?", t.StateID, t.SessionEpoch, s.cfg.Binding.AgentID).Take(&st).Error; err != nil {
			return err
		}
		if t.Status == "running" {
			var pending int64
			if err := tx.Model(&task{}).Where("turn_id=? AND status='registered'", t.ID).Count(&pending).Error; err != nil {
				return err
			}
			if pending > 0 {
				if err := s.blockTurn(tx, t, "execution_failed"); err != nil {
					return err
				}
				t.Status = "blocked"
				return nil
			}
		}
		t.ExecutionEpoch++
		t.LeaseUntil = s.cfg.Clock().Add(s.cfg.Timeout + 5*time.Second).UnixMilli()
		r := s.head(tx).Where("id=? AND execution_epoch=?", t.ID, t.ExecutionEpoch-1).
			Updates(map[string]any{"status": "running", "execution_epoch": t.ExecutionEpoch, "lease_until": t.LeaseUntil})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if st.ContextCipher != "" {
			if err := s.read(st.ContextCipher, &prior); err != nil {
				// Never resume a partially decoded thread or let a damaged
				// conversation stall other users on this channel.
				prior = conversation{}
				return tx.Model(&st).Update("context_cipher", "").Error
			}
			// Until a matching answer is acknowledged the writer may have
			// altered the SDK thread. A successor can recover facts only.
			if prior.ThreadID != "" {
				saved := prior
				saved.ThreadID = ""
				cipher, err := s.seal(saved)
				if err != nil {
					return err
				}
				return tx.Model(&st).Update("context_cipher", cipher).Error
			}
		}
		return nil
	})
	return t, prior, err
}

func (s *Service) current(ctx context.Context, t turn) error {
	db := s.cfg.DB.WithContext(ctx)
	if err := s.check(db, false); err != nil {
		return err
	}
	var n int64
	err := db.Model(&turn{}).Where("id=? AND session_epoch=? AND status='running' AND execution_epoch=? AND lease_until>?", t.ID, t.SessionEpoch, t.ExecutionEpoch, s.now()).Count(&n).Error
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	return nil
}

// Only the original two failures permit independent recovery, including
// a directly requested handoff. New HTTP diagnostics are informational.
func providerFailure(err error) bool {
	return errors.Is(err, codex.ErrProviderUsageLimit) || errors.Is(err, codex.ErrProviderUnavailable)
}

// Process runs one available turn. The caller can drain this method after a
// restart. No database lock is held during media, tool or SDK operations.
func (s *Service) Process(ctx context.Context) (bool, error) {
	t, prior, err := s.claim(ctx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	run, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	if t.Status == "blocked" {
		return true, ErrUnverified
	}
	active := &execution{cancel}
	s.active.Store(t.ID, active)
	defer s.active.CompareAndDelete(t.ID, active)
	if err := s.current(run, t); err != nil {
		return true, err
	}
	var in input
	if err := s.read(t.InputCipher, &in); err != nil {
		r := s.cfg.DB.WithContext(ctx).Model(&turn{}).Where("id=? AND status='running' AND execution_epoch=?", t.ID, t.ExecutionEpoch).
			Updates(map[string]any{"status": "blocked", "lease_until": 0})
		return true, errors.Join(ErrInput, r.Error)
	}
	s.bindCardQuote(run, t, in.Message, &prior)
	var out output
	if err := s.archiveScreenshots(run, t, &in); err != nil && run.Err() == nil {
		return true, err
	}
	started := time.Now()
	view, runErr := s.executionView(run)
	// Only actual loads for a new turn are recorded. Delivery and
	// verification also resolve a view but do not start a new turn.
	if runErr == nil && view.publicationID != "" && view.cfg.ObservePublication != nil {
		view.cfg.ObservePublication(run, view.publicationID, view.cfg.Knowledge, view.cfg.PublicationModel)
	}
	if s.cfg.ProductDB != nil {
		s.observePhase(t, "prepare", started, runErr)
	}
	checked := map[string]string{}
	var traceMu sync.Mutex
	if runErr == nil {
		if view != s {
			observe := view.cfg.Observe
			view.cfg.Observe = func(d Diagnostic) {
				switch d.Stage {
				case "retrieval", "retrieval_vector", "retrieval_keyword", "retrieval_wiki", "wiki_search", "wiki_read_page", "source_verify", "history_search", "history_read", "guidance", "read_document":
					traceMu.Lock()
					checked[d.Stage] = d.Outcome
					if d.Stage == "read_document" && len(d.Sources) > 0 {
						checked["read_document_refs"] = strings.Join(d.Sources, ",")
					}
					traceMu.Unlock()
				}
				if observe != nil {
					observe(d)
				}
			}
		}
		if view != s && len(view.cfg.ArchiveKey) != 0 {
			view.provenance = &ReplyProvenance{Publication: view.publicationID, Snapshot: view.cfg.Supplements.Version(), Guidance: GuidanceRevision}
		}
		out, runErr = view.execute(run, t, in, prior)
		if runErr == nil && !s.accepts(run, out.Snapshot) {
			s.observe(t, time.Time{}, Diagnostic{Stage: "verification", Outcome: "snapshot_not_current"})
			runErr = ErrUnverified
		}
	}
	if run.Err() != nil {
		runErr = run.Err()
	}
	// Faults have a fixed, non-model reply. Never fall through to ordinary QA.
	failure := ""
	handoffCheck := ""
	handoffFailed := false
	if runErr != nil {
		switch {
		case errors.Is(runErr, ErrAgent):
			failure = "agent_unavailable"
		case errors.Is(runErr, ErrRuntime), errors.Is(runErr, codex.ErrSDK), errors.Is(runErr, codex.ErrConfiguration):
			failure = "runtime_unavailable"
		case errors.Is(runErr, codex.ErrProviderAuth):
			failure = "provider_auth"
		case errors.Is(runErr, codex.ErrProviderRateLimit):
			failure = "provider_rate_limit"
		case errors.Is(runErr, codex.ErrProviderUsageLimit), errors.Is(runErr, codex.ErrProviderQuota):
			failure = "provider_usage_limit"
		case errors.Is(runErr, codex.ErrProviderUnavailable), errors.Is(runErr, codex.ErrProviderHTTP503):
			failure = "provider_unavailable"
		case errors.Is(runErr, codex.ErrTurn):
			failure = "sdk_turn_failed"
		case errors.Is(runErr, codex.ErrResult):
			failure = "invalid_model_result"
		case errors.Is(runErr, ErrUnverified):
			failure = "unverified_output"
		case errors.Is(runErr, context.DeadlineExceeded):
			failure = "timeout"
		default:
			failure = "execution_failed"
		}
		imageNotice := out.imageNotice
		receipt, snapshot := out.issueReceipt, out.Snapshot
		next, verifiedCheck, resultStage := out.Next, out.verifiedCheck, out.verifiedStage
		caseID := out.TicketCaseID
		if next != nil {
			caseID = next.CaseID
		}
		out = output{Body: "本轮未能完成排查，请稍后重试。", TicketCaseID: caseID}
		switch failure {
		case "provider_auth":
			out.Body = "模型服务拒绝访问，本轮未完成排查。请联系管理员核对模型服务的鉴权配置和使用权限。"
		case "provider_rate_limit":
			out.Body = "模型服务繁忙，请求受到限流。本轮未完成排查，请稍后重试。"
		case "timeout":
			out.Body = "本轮排查超时，尚未收到完整结果。请稍后重试。"
		case "provider_usage_limit":
			out.Body = "模型服务用量已达上限，本轮未完成排查。请联系管理员核对可用额度。"
		case "provider_unavailable":
			out.Body = "模型服务暂时不可用，本轮未完成排查。请稍后重试，若持续出现请联系管理员检查模型服务。"
		}
		if s.cfg.CorpID != "" && directHandoffReport(in.Message) != "" {
			// plan blocks a failed turn with a pending registration. Only a
			// turn with no registration can deliver this failure message.
			handoffFailed = true
			out.Body = handoffFailure
			switch failure {
			case "provider_auth":
				out.Body = "模型服务拒绝访问，本轮未登记转研，未通知研发。请联系管理员核对模型服务的鉴权配置和使用权限，恢复后再提交原问题和转研请求。"
			case "provider_rate_limit":
				out.Body = "模型服务繁忙，请求受到限流。本轮未登记转研，未通知研发。请稍后重发原问题和转研请求。"
			case "timeout":
				out.Body = "本轮处理超时，未登记转研，未通知研发。请稍后重发原问题和转研请求。"
			case "provider_usage_limit":
				out.Body = "模型服务用量已达上限，本轮未登记转研，未通知研发。请联系管理员核对可用额度，恢复后再提交原问题和转研请求。"
			case "provider_unavailable":
				out.Body = "模型服务暂时不可用，本轮未登记转研，未通知研发。请稍后重发原问题和转研请求。"
			}
		} else if resultStage == "screen_request" && next != nil && next.Question != nil &&
			ctx.Err() == nil && s.accepts(ctx, next.Snapshot) {
			body := next.Question.Question
			if failure == "timeout" {
				body = "本轮排查超时，尚未收到完整结果。\n\n" + body
			} else if screenLimit(runErr) {
				body = out.Body + "\n\n" + body
			}
			out = output{Body: body, Next: next, Snapshot: next.Snapshot, verifiedStage: resultStage}
		} else if resultStage == "proxy_screen_check" && verifiedCheck != "" && next != nil &&
			next.LastGuidance == verifiedCheck && next.Snapshot != "" && ctx.Err() == nil && s.accepts(ctx, next.Snapshot) {
			out = output{Body: verifiedCheck, Composed: true, Next: next, Snapshot: next.Snapshot, verifiedStage: resultStage}
		} else if screenLimit(runErr) && next != nil && next.PendingScreen != nil && next.Question != nil &&
			next.Question.Question == screenOwnerQuestion && next.Snapshot != "" && s.accepts(run, next.Snapshot) {
			out.Body += "\n\n" + screenOwnerQuestion
			out.Next, out.Snapshot = next, next.Snapshot
		} else if providerFailure(runErr) && receipt != "" && snapshot != "" && s.accepts(run, snapshot) {
			out = output{Body: receipt, Snapshot: snapshot, TicketCaseID: caseID, verifiedStage: "issue_reply"}
		} else if (providerFailure(runErr) || failure == "invalid_model_result") && verifiedCheck != "" && next != nil &&
			next.LastGuidance == verifiedCheck && next.Snapshot != "" && s.accepts(run, next.Snapshot) {
			out = output{Body: verifiedCheck, Composed: true, Next: next, Snapshot: next.Snapshot,
				LinkIndex: next.LastLinkIndex, verifiedStage: resultStage}
		} else if failure == "timeout" && next != nil && next.ProbeRequest != "" && next.ProbeRequest == next.probeTimeout() &&
			ctx.Err() == nil && s.accepts(ctx, next.Snapshot) {
			// The execution deadline has expired. Revalidate the snapshot
			// using the worker's live context, as for the commit below.
			out = output{Body: next.ProbeRequest, Next: next, Snapshot: next.Snapshot}
		} else if (failure == "invalid_model_result" || errors.Is(runErr, codex.ErrTurn) || failure == "unverified_output") &&
			next != nil && next.ProbeRequest != "" && s.accepts(run, next.Snapshot) {
			invalid := failure == "invalid_model_result"
			packet := (invalid || providerFailure(runErr)) && next.ProbeRequest == next.packetFollowup()
			if accessPrompt(next.ProbeRequest) || packet || invalid && (next.ProbeRequest == loadCheck || next.ProbeRequest == menuReleaseCheck ||
				next.ProbeRequest == next.probeFailure(invalidProbe)) {
				out = output{Body: next.ProbeRequest, Next: next, Snapshot: next.Snapshot}
			}
		}
		if imageNotice != "" {
			out.Body += "\n\n" + imageNotice
		}
		if out.Next == nil && resultStage == "field_history" && next != nil && len(next.Recent) != 0 &&
			!handoffFailed && ctx.Err() == nil && s.accepts(ctx, next.Snapshot) {
			out.Next, out.Snapshot = next, next.Snapshot
		}
	}
	err = s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, false); err != nil {
			return err
		}
		var st session
		if err := lock(tx).Where("id=?", t.StateID).Take(&st).Error; err != nil {
			return err
		}
		if st.SessionEpoch != t.SessionEpoch {
			return ErrStale
		}
		var head turn
		if err := lock(tx).Where("id=? AND status='running' AND execution_epoch=? AND lease_until>?", t.ID, t.ExecutionEpoch, s.now()).Take(&head).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrStale
			}
			return err
		}
		caseID := out.TicketCaseID
		if out.Next != nil {
			caseID = out.Next.CaseID
		}
		// A bare image starts on a provisional ticket. Only a confirmed
		// same-device answer can move its original, already delivered turn.
		// The attachment stays keyed by its own turn ID and image number.
		if owner := prior.PendingScreen; owner != nil && caseID == owner.CaseID && caseID != "" && (runErr == nil || screenLimit(runErr)) {
			r := tx.Model(&turn{}).Where("id=? AND ticket_id=id AND state_id=? AND session_epoch=? AND binding_revision=?",
				prior.CaseID, t.StateID, t.SessionEpoch, t.BindingRevision).
				Where("seq=? AND kind='question' AND status='sent'", prior.AcceptedSeq).Update("ticket_id", caseID)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return ErrStale
			}
		}
		if caseID != "" && caseID != head.TicketID {
			if err := tx.Model(&head).Update("ticket_id", caseID).Error; err != nil {
				return err
			}
		}
		// A question queued before the archive migration may still carry its
		// transient input. Capture it before a successful delivery clears it.
		if head.ArchiveInputCipher == "" && len(s.cfg.ArchiveKey) > 0 {
			archive, err := s.archiveInput(tx, in.Message)
			if err != nil {
				return err
			}
			if err := tx.Model(&head).Update("archive_input_cipher", archive).Error; err != nil {
				return err
			}
			head.ArchiveInputCipher = archive
		}
		if out.Next != nil {
			if err := s.archiveTicketProducts(tx, head, out.Next.Site); err != nil {
				return err
			}
		}
		planned, err := s.plan(tx, t, &out, runErr != nil)
		if errors.Is(err, duty.ErrDecision) {
			reason := "invalid_decision"
			handoffCheck = "decision_shape"
			var rejection handoffRejection
			if errors.As(err, &rejection) {
				handoffCheck = string(rejection)
			}
			if runErr != nil {
				reason = "execution_failed"
				handoffCheck = reason
			} else {
				runErr = ErrUnverified
			}
			if handoffCheck != "missing_registration" || !requestsHandoff(in.Message) && directHandoffReport(in.Message) == "" {
				return s.blockTurn(tx, head, reason)
			}
			// The user requested a transfer, but the model supplied only
			// unregistered IDs. There is no event to reference or reopen.
			handoffFailed = true
			out, err = output{Body: handoffFailure}, nil
		}
		if err != nil {
			return err
		}
		// A failed new application must not leave a previous incident as
		// the target of "转研进度？", even if the failure receipt is lost.
		// Keep only the case link, never a model thread or a new decision.
		if handoffFailed && head.TicketID == t.ID {
			out.Next = &conversation{CaseID: t.ID, Original: in.Message.Text, Revision: t.BindingRevision}
		}
		if view != nil {
			view.attachProvenance(&out)
		}
		cipher, err := s.seal(out)
		if err != nil {
			return err
		}
		r := tx.Model(&turn{}).Where("id=? AND status='running' AND execution_epoch=? AND lease_until>?", t.ID, t.ExecutionEpoch, s.now()).
			Updates(map[string]any{"status": "committed", "result_cipher": cipher, "lease_until": 0, "failure_code": failure})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrStale
		}
		// Committing a successful turn consumes the previous question. Retain
		// user input, but never activate an unacknowledged candidate question,
		// a draft answer or a new SDK thread. A failed delivery can still
		// repeat the last accepted extract from this binding and snapshot.
		if next := out.Next; next != nil {
			saved := conversation{CaseID: next.CaseID, Original: next.Original, Facts: next.Facts, Site: next.Site,
				Revision: next.Revision, Snapshot: next.Snapshot}
			// A product correction invalidates the old steps even if the
			// explanatory notice cannot be delivered.
			if next.ScopeNotice == "" && prior.Revision == next.Revision && prior.Snapshot == next.Snapshot {
				saved.LastGuidance, saved.AcceptedSeq, saved.AskedAt = prior.LastGuidance, prior.AcceptedSeq, prior.AskedAt
				saved.LastComposed = prior.LastComposed
				saved.LastSources = prior.LastSources
				saved.LastImageIDs = prior.LastImageIDs
				saved.LastLinkIndex = prior.LastLinkIndex
			}
			value, err := s.seal(saved)
			if err != nil {
				return err
			}
			if err := tx.Model(&st).Update("context_cipher", value).Error; err != nil {
				return err
			}
		}
		if runErr == nil && !planned && out.gapReason == "" && out.Next != nil &&
			(!out.Composed || strings.Contains(in.Message.Text, "历史工单")) {
			traceMu.Lock()
			for _, stage := range []string{"history_search", "history_read", "source_verify", "retrieval"} {
				switch checked[stage] {
				case "unavailable", "login_required", "error":
					out.gapReason = "source_unavailable"
				}
			}
			traceMu.Unlock()
		}
		if out.gapReason != "" && runErr == nil && !planned {
			traceMu.Lock()
			gapErr := s.recordGap(tx, t, out, view, checked)
			traceMu.Unlock()
			if gapErr != nil {
				return gapErr
			}
		}
		if planned {
			return s.commitEvents(tx, t, &out)
		}
		return enqueue(tx, t)
	})
	if err != nil {
		s.observe(t, started, Diagnostic{Stage: "execute", Outcome: "commit_failed"})
		return true, err
	}
	if handoffCheck != "" {
		s.observe(t, time.Time{}, Diagnostic{Stage: "handoff_check", Outcome: handoffCheck})
	}
	if failure == "" {
		switch {
		case runErr != nil:
			// Only an invalid escalation decision introduces a new failure
			// after execution. Observe it outside the database transaction.
			s.observe(t, time.Time{}, Diagnostic{Stage: "verification", Outcome: "invalid_decision"})
			failure = "unverified_output"
		case out.Composed:
			failure = "composed"
		case out.Next != nil && out.Next.Question != nil:
			failure = "clarify"
		case len(out.Events) > 0:
			failure = "escalation"
		default:
			failure = "recorded"
		}
	}
	if runErr != nil && out.Body != "" {
		kind := "retry"
		if handoffFailed {
			kind = "handoff"
		} else if out.verifiedStage == "screen_request" || out.verifiedStage == "proxy_screen_check" {
			kind = out.verifiedStage
		} else if out.verifiedStage == "issue_reply" {
			kind = "issue_reply"
			s.observe(t, time.Time{}, Diagnostic{Stage: "issue_reply", Outcome: "notice"})
		} else if out.Composed && providerFailure(runErr) {
			kind = out.verifiedStage
		} else if out.Composed && failure == "invalid_model_result" {
			kind = "diagnostic_check"
		} else if out.Next != nil && out.Next.ProbeRequest != "" && out.Body == out.Next.ProbeRequest {
			switch {
			case out.Body == loadCheck:
				kind = "active_node"
			case out.Body == menuReleaseCheck:
				kind = "menu_version"
			case accessPrompt(out.Body):
				kind = "access"
			default:
				kind = "packet"
			}
		} else if strings.HasPrefix(failure, "provider_") {
			kind = "provider"
		}
		s.observe(t, time.Time{}, Diagnostic{Stage: "failure_reply", Outcome: kind})
	}
	s.observe(t, started, Diagnostic{Stage: "execute", Outcome: failure})
	return true, runErr
}
