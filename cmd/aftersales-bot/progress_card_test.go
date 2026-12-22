package main

import (
	"context"
	"errors"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/stretchr/testify/require"
)

type cardStoreStub struct{ card aftersales.ProgressCard }

func (s *cardStoreStub) ProgressTurns(context.Context, []string) ([]aftersales.ProgressTurn, error) {
	return nil, nil
}
func (s *cardStoreStub) ProgressCards(context.Context, []string) ([]aftersales.ProgressCard, error) {
	return nil, nil
}
func (s *cardStoreStub) ProgressCard(context.Context, string) (aftersales.ProgressCard, bool, error) {
	return s.card, s.card.Status != "", nil
}
func (s *cardStoreStub) ReserveProgressCard(_ context.Context, turnID, template string, ids []string) (bool, error) {
	if s.card.Status != "" {
		return false, nil
	}
	s.card = aftersales.ProgressCard{TurnID: turnID, Template: template, AtUserIDs: ids, Status: "creating"}
	return true, nil
}
func (s *cardStoreStub) AdvanceProgressCard(_ context.Context, _, from, to, _ string) (bool, error) {
	if s.card.Status != from {
		return false, nil
	}
	s.card.Status = to
	return true, nil
}

type cardAPIStub struct {
	finished, closed, unconfirmed int
	finishErr                     error
	quoteToken                    string
	createReceipt                 dingtalk.SupportCardReceipt
	questions                     []dingtalk.SupportCardQuestion
	progress                      []string
}

func (a *cardAPIStub) CreateSupportCard(_ context.Context, _, _, _ string, _ map[string]string, question dingtalk.SupportCardQuestion) (dingtalk.SupportCardReceipt, error) {
	a.questions = append(a.questions, question)
	if a.createReceipt.CarrierID != "" {
		return a.createReceipt, nil
	}
	return dingtalk.SupportCardReceipt{}, errors.New("unexpected create")
}
func (a *cardAPIStub) UpdateSupportCardProgress(_ context.Context, _, _, progress string, question dingtalk.SupportCardQuestion) error {
	a.questions = append(a.questions, question)
	a.progress = append(a.progress, progress)
	return nil
}
func (a *cardAPIStub) CloseSupportCard(_ context.Context, _, _, _ string, _ bool, question dingtalk.SupportCardQuestion) error {
	a.questions = append(a.questions, question)
	a.closed++
	return nil
}
func (a *cardAPIStub) MarkSupportCardUnconfirmed(context.Context, string, string) error {
	a.unconfirmed++
	return nil
}
func (a *cardAPIStub) FinishSupportCard(_ context.Context, _, _ string, _ dingtalk.SupportDelivery, quoteToken string, question dingtalk.SupportCardQuestion) error {
	a.questions = append(a.questions, question)
	a.finished++
	a.quoteToken = quoteToken
	return a.finishErr
}

func TestProgressCardSchedulesThinkingBeforeAgentDiagnostic(t *testing.T) {
	store := &cardStoreStub{}
	api := &cardAPIStub{createReceipt: dingtalk.SupportCardReceipt{CarrierID: "carrier"}}
	cards := &progressCards{options: options{chat: "room", maxBytes: 4096, maxMentions: 3, cardTemplate: dingtalk.SupportCardStructured}, service: store, api: api}
	turn := aftersales.ProgressTurn{TurnID: "turn", ChatID: "room", SourceMessageID: "original-question-message", Status: "running", DiagnosticID: "diagnostic", QuestionPreview: "本轮原问题", ReplyToUserID: "asker", AskerName: "提问者", AtUserIDs: []string{"asker"}, MentionNames: map[string]string{"asker": "提问者"}}
	question := dingtalk.SupportCardQuestion{ChatID: turn.ChatID, MessageID: turn.SourceMessageID, Preview: turn.QuestionPreview, AskerID: turn.ReplyToUserID, AskerName: turn.AskerName}
	cards.start(t.Context(), turn)
	require.Equal(t, "open", store.card.Status)
	require.Equal(t, []dingtalk.SupportCardQuestion{question}, api.questions)
	cards.syncTurn(t.Context(), turn)
	require.Equal(t, []string{"正在思考…"}, api.progress)
	cards.observe(aftersales.Diagnostic{Turn: turn.DiagnosticID, Stage: "retrieval"})
	cards.syncTurn(t.Context(), turn)
	require.Equal(t, []string{"正在思考…", "正在检索产品知识库…"}, api.progress)
	require.Equal(t, []dingtalk.SupportCardQuestion{question, question, question}, api.questions)
}

func TestProgressCardSenderKeepsVerifiedDeliverySemantics(t *testing.T) {
	for _, tc := range []struct {
		name, initial, product, wantStatus, wantCard string
		mentions                                     []string
		finishErr                                    error
		finished, closed, unconfirmed, fallback      int
	}{
		{"ordinary", "open", "", "sent", "answered", nil, nil, 1, 0, 0, 0},
		{"confirmed retry", "answered", "", "sent", "answered", nil, nil, 0, 0, 0, 0},
		{"unknown answer", "open", "", "unknown", "unconfirmed", nil, errors.New("offline"), 1, 0, 1, 0},
		{"unknown retry", "unconfirmed", "", "unknown", "unconfirmed", nil, nil, 0, 0, 0, 0},
		{"late roster", "open", "nsag", "sent", "closed", []string{"developer"}, nil, 0, 1, 0, 1},
		{"same developer", "open", "nsag", "sent", "closed", []string{"asker"}, nil, 0, 1, 0, 1},
		{"later roster", "answered", "nsag", "sent", "answered", []string{"developer"}, nil, 0, 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &cardStoreStub{card: aftersales.ProgressCard{TurnID: "turn", Template: dingtalk.SupportCardStructured, AtUserIDs: []string{"asker"}, Status: tc.initial, CarrierID: "carrier"}}
			api := &cardAPIStub{finishErr: tc.finishErr}
			key := make([]byte, 32)
			cards := &progressCards{options: options{chat: "room", maxBytes: 4096, maxMentions: 3, key: key}, service: store, api: api}
			fallback := 0
			send := cards.sender(func(_ context.Context, d aftersales.Delivery) aftersales.Confirmation {
				fallback++
				require.Equal(t, tc.mentions, d.AtUserIDs)
				return aftersales.Confirmation{Status: "sent", MessageID: "actual-message"}
			})
			delivery := aftersales.Delivery{TurnID: "turn", ChatID: "room", MessageID: "original-question-message", QuestionPreview: "本轮原问题", Text: "已核验答复。", ReplyToUserID: "asker", AskerName: "提问者", ProductID: tc.product, AtUserIDs: tc.mentions}
			got := send(t.Context(), delivery)
			require.Equal(t, tc.wantStatus, got.Status)
			require.Equal(t, tc.wantCard, store.card.Status)
			require.Equal(t, tc.finished, api.finished)
			require.Equal(t, tc.closed, api.closed)
			require.Equal(t, tc.unconfirmed, api.unconfirmed)
			require.Equal(t, tc.fallback, fallback)
			if tc.finished != 0 {
				require.Equal(t, ingress.CardQuoteToken(key, "turn"), api.quoteToken)
			}
			if tc.finished != 0 || tc.closed != 0 {
				require.Equal(t, []dingtalk.SupportCardQuestion{{ChatID: delivery.ChatID, MessageID: delivery.MessageID, Preview: delivery.QuestionPreview, AskerID: delivery.ReplyToUserID, AskerName: delivery.AskerName}}, api.questions)
			}
			if fallback == 0 {
				require.Empty(t, got.MessageID, "carrier ID is not an IM message ID")
			}
		})
	}
}
