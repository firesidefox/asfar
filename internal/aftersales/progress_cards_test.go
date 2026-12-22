package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestProgressCardPersistsCreationAndAnswerBoundaries(t *testing.T) {
	c := setup(t)
	c.CorpID = "corp"
	s := open(t, c)
	m := message("question", ingress.UserIdentity("corp", "alice"), "问题", 100)
	m.ReplyStaffID = "alice"
	accepted := receive(t, s, m)
	id := accepted.TurnID

	reserve, err := s.ReserveProgressCard(t.Context(), id, "template", []string{"someone-else"})
	require.ErrorIs(t, err, a.ErrInput)
	require.False(t, reserve)
	reserve, err = s.ReserveProgressCard(t.Context(), id, "template", []string{"alice"})
	require.NoError(t, err)
	require.True(t, reserve)
	var cipher string
	require.NoError(t, c.DB.Table("support_progress_cards").Where("turn_id=?", id).Pluck("at_user_ids_cipher", &cipher).Error)
	require.NotContains(t, cipher, "alice", "initial mention recipients must be encrypted at rest")

	s = open(t, c)
	reserve, err = s.ReserveProgressCard(t.Context(), id, "new-template", []string{"alice"})
	require.NoError(t, err)
	require.False(t, reserve, "a creation must never be repeated after a restart")
	cards, err := s.ProgressCards(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.Equal(t, "creating", cards[0].Status)
	require.Equal(t, "template", cards[0].Template)
	require.Equal(t, []string{"alice"}, cards[0].AtUserIDs)
	require.Positive(t, cards[0].UpdatedMS)

	advance := func(from, to, carrierID string, expected bool) {
		t.Helper()
		ok, err := s.AdvanceProgressCard(t.Context(), id, from, to, carrierID)
		require.NoError(t, err)
		require.Equal(t, expected, ok)
	}
	advance("creating", "open", "carrier-id", true)
	advance("creating", "open", "duplicate-id", false)
	advance("open", "answering", "conflicting-id", false)
	advance("open", "answering", "", true)

	s = open(t, c)
	card, found, err := s.ProgressCard(t.Context(), id)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "answering", card.Status)
	require.Equal(t, "carrier-id", card.CarrierID)
	advance("answering", "answered", "", true)

	require.NoError(t, c.DB.Exec("UPDATE support_turns SET status='sent' WHERE id=?", id).Error)
	cards, err = s.ProgressCards(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, cards)
	cards, err = s.ProgressCards(t.Context(), []string{id})
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.Equal(t, "answered", cards[0].Status)
	require.Equal(t, "carrier-id", cards[0].CarrierID)

	c.OnlyChatID = "another-room"
	s = open(t, c)
	_, found, err = s.ProgressCard(t.Context(), id)
	require.NoError(t, err)
	require.False(t, found)
	cards, err = s.ProgressCards(t.Context(), []string{id})
	require.NoError(t, err)
	require.Empty(t, cards)
}

func TestProgressCardAllowsFirstCommittedDeliveryOnly(t *testing.T) {
	c := setup(t)
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return ask("product", "请确认产品"), nil
	})
	s := open(t, c)
	first := receive(t, s, message("quick", "a", "问题", 100))
	process(t, s)
	worked, err := s.Deliver(t.Context(), func(ctx context.Context, d a.Delivery) a.Confirmation {
		reserved, err := s.ReserveProgressCard(ctx, first.TurnID, "template", nil)
		require.NoError(t, err)
		require.True(t, reserved)
		return a.Confirmation{Status: "sent", MessageID: "carrier"}
	})
	require.NoError(t, err)
	require.True(t, worked)

	second := receive(t, s, message("later", "b", "其他问题", 101))
	process(t, s)
	deliver(t, s, "sent")
	// A subsequent task (for example, another product notification) can
	// leave the same turn committed while an earlier reply was delivered.
	require.NoError(t, c.DB.Exec("UPDATE support_turns SET status='committed' WHERE id=?", second.TurnID).Error)
	reserved, err := s.ReserveProgressCard(t.Context(), second.TurnID, "template", nil)
	require.NoError(t, err)
	require.False(t, reserved)
}

func TestProgressCardClosesCancelledQuestionAfterRestart(t *testing.T) {
	c := setup(t)
	s := open(t, c)
	accepted := receive(t, s, message("question", "a", "问题", 100))
	reserved, err := s.ReserveProgressCard(t.Context(), accepted.TurnID, "template", nil)
	require.NoError(t, err)
	require.True(t, reserved)
	receive(t, s, message("clear", "a", "/clear", 101))
	s = open(t, c)
	cards, err := s.ProgressCards(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, cards, 1, "unfinished cards survive cancellation")
	for _, step := range [][2]string{{"creating", "closing"}, {"closing", "closed"}} {
		ok, err := s.AdvanceProgressCard(t.Context(), accepted.TurnID, step[0], step[1], "")
		require.NoError(t, err)
		require.True(t, ok)
	}
	cards, err = s.ProgressCards(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, cards)
}

func TestProgressCardKeepsUnconfirmedAnswerAndFailedCloseTerminal(t *testing.T) {
	c := setup(t)
	s := open(t, c)
	for _, tc := range []struct {
		status string
		steps  [][2]string
	}{
		{"unconfirmed", [][2]string{{"creating", "open"}, {"open", "answering"}, {"answering", "unconfirmed"}}},
		{"failed", [][2]string{{"creating", "closing"}, {"closing", "failed"}}},
	} {
		accepted := receive(t, s, message(tc.status, tc.status, "问题", 100))
		reserved, err := s.ReserveProgressCard(t.Context(), accepted.TurnID, "template", nil)
		require.NoError(t, err)
		require.True(t, reserved)
		for _, step := range tc.steps {
			ok, err := s.AdvanceProgressCard(t.Context(), accepted.TurnID, step[0], step[1], "")
			require.NoError(t, err)
			require.True(t, ok)
		}
		require.NoError(t, c.DB.Exec("UPDATE support_turns SET status='unknown' WHERE id=?", accepted.TurnID).Error)
		cards, err := s.ProgressCards(t.Context(), nil)
		require.NoError(t, err)
		require.Empty(t, cards, "terminal progress rows should not be repeatedly reconciled")
		cards, err = s.ProgressCards(t.Context(), []string{accepted.TurnID})
		require.NoError(t, err)
		require.Len(t, cards, 1)
		require.Equal(t, tc.status, cards[0].Status)
	}
}

func TestProgressCardDoesNotStartAfterServiceGroupDisabled(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ConfiguredGroupsOnly = true
	s := open(t, p.c)
	m := message("question", ingress.UserIdentity("corp", "a"), "问题", p.now.UnixMilli())
	m.ReplyStaffID = "a"
	accepted := receive(t, s, m)
	var calendar roster.Calendar
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
	calendar.Groups[0].Enabled = false
	p.call(t, "PUT", "/roster", calendar, 200)
	reserved, err := s.ReserveProgressCard(t.Context(), accepted.TurnID, "template", []string{"a"})
	require.NoError(t, err)
	require.False(t, reserved)
}
