package duty_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/stretchr/testify/require"
)

var beforeMidnight = time.Date(2026, 12, 17, 15, 59, 59, 0, time.UTC)

func add(t *testing.T, s *duty.Session, product, object string) duty.Registration {
	t.Helper()
	r, err := s.Register(duty.Request{ProductID: product, ObjectRef: object, Reason: "需确认策略", Summary: "设备登录失败"}, beforeMidnight)
	require.NoError(t, err)
	return r
}
func confirm(r duty.Registration) duty.Decision {
	return duty.Decision{EventID: r.EventID, ProductID: r.ProductID,
		ConfirmRefs: []string{r.MatterRef}, CancelRefs: []string{},
		Details:       map[string]duty.Detail{r.MatterRef: {Summary: r.ObjectRef + "登录失败", Pending: []string{"核对策略"}, VerificationRefs: []string{}}},
		CancelReasons: map[string]string{},
	}
}
func cancel(r duty.Registration) duty.Decision {
	return duty.Decision{EventID: r.EventID, ProductID: r.ProductID,
		ConfirmRefs: []string{}, CancelRefs: []string{r.MatterRef}, Details: map[string]duty.Detail{},
		CancelReasons: map[string]string{r.MatterRef: "已查明"},
	}
}
func encode(t *testing.T, ds ...duty.Decision) []json.RawMessage {
	t.Helper()
	raw := make([]json.RawMessage, len(ds))
	for i, d := range ds {
		data, err := json.Marshal(d)
		require.NoError(t, err)
		raw[i] = data
	}
	return raw
}

func TestT55OnlyStandbyRemainsPending(t *testing.T) {
	s, err := duty.NewSession("case-1", nil)
	require.NoError(t, err)
	a := add(t, s, "nsag", "主机")
	b := add(t, s, "nsag", "备机")
	c := add(t, s, "ca", "签发端")
	require.Equal(t, a.EventID, b.EventID)
	require.NotEqual(t, a.MatterRef, b.MatterRef)
	require.NotEqual(t, a.EventID, c.EventID)
	d := confirm(b)
	d.CancelRefs = []string{a.MatterRef}
	d.CancelReasons[a.MatterRef] = "已解决"
	events, err := s.Decide(encode(t, d, cancel(c)))
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, "pending", events[0].Status)
	require.Equal(t, []string{b.MatterRef}, events[0].ConfirmRefs)
	require.Equal(t, "cancelled", events[1].Status)
	require.Equal(t, "cancelled", s.Lookup("nsag")[0].Status)
	require.Equal(t, "pending", s.Lookup("nsag")[1].Status)
}

func TestT09OneMessagePerProductWithCompleteRoster(t *testing.T) {
	s, err := duty.NewSession("case", nil)
	require.NoError(t, err)
	a := add(t, s, "nsag", "主机")
	b := add(t, s, "nsag", "备机")
	c := add(t, s, "ca", "签发端")
	d := confirm(a)
	d.ConfirmRefs = append(d.ConfirmRefs, b.MatterRef)
	d.Details[b.MatterRef] = confirm(b).Details[b.MatterRef]
	events, err := s.Decide(encode(t, d, confirm(c)))
	require.NoError(t, err)
	roster := duty.Roster{
		{ProductID: "nsag", Date: "2026-12-17", StaffID: "one", CorpID: "corp", Name: "张三", Enabled: true},
		{ProductID: "nsag", Date: "2026-12-17", StaffID: "two", CorpID: "corp", Name: "李四", Enabled: true},
		{ProductID: "nsag", Date: "2026-12-17", StaffID: "three", CorpID: "corp", Name: "王五", Enabled: true},
		{ProductID: "ca", Date: "2026-12-17", StaffID: "four", CorpID: "corp", Name: "赵六", Enabled: true},
		{ProductID: "nsag", Date: "2026-12-18", StaffID: "five", CorpID: "corp", Name: "次日", Enabled: true},
	}
	roster = append(roster, roster[0])
	n, err := events[0].Notification(roster)
	require.NoError(t, err)
	require.Equal(t, []string{"one", "two", "three"}, n.UserIDs)
	require.NotContains(t, n.Text, "@one", "the delivery adapter must render each mention only once")
	require.Contains(t, n.Text, "主机登录失败")
	require.Contains(t, n.Text, "备机登录失败")
	require.NotContains(t, n.Text, "签发端")
	require.NotContains(t, n.Text, "次日")
	require.Equal(t, a.EventID, n.EventID)
	n, err = events[1].Notification(roster)
	require.NoError(t, err)
	require.Equal(t, []string{"four"}, n.UserIDs)
}

func TestT12OriginalDayAndNoPartialRoster(t *testing.T) {
	s, err := duty.NewSession("case", nil)
	require.NoError(t, err)
	a := add(t, s, "nsag", "主机")
	b, err := s.Register(duty.Request{ProductID: "nsag", ObjectRef: "备机", Reason: "原因", Summary: "异常"}, beforeMidnight.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, "2026-12-17", b.Date)
	ca, err := s.Register(duty.Request{ProductID: "ca", Reason: "原因", Summary: "异常"}, beforeMidnight.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, "2026-12-18", ca.Date)
	d := confirm(b)
	d.CancelRefs = []string{a.MatterRef}
	d.CancelReasons[a.MatterRef] = "已解决"
	events, err := s.Decide(encode(t, d, cancel(ca)))
	require.NoError(t, err)
	ok := duty.Shift{ProductID: "nsag", Date: "2026-12-17", StaffID: "A", CorpID: "corp", Name: "甲", Enabled: true}
	disabled, invalid, other := ok, ok, ok
	disabled.StaffID = "B"
	disabled.Enabled = false
	invalid.StaffID = ""
	other.CorpID = "another"
	for _, roster := range []duty.Roster{nil, {ok, disabled}, {ok, invalid}, {ok, other}} {
		n, err := events[0].Notification(roster)
		require.ErrorIs(t, err, duty.ErrRoster)
		require.Zero(t, n)
	}
	n, err := events[0].Notification(duty.Roster{ok})
	require.NoError(t, err)
	require.NotContains(t, n.Text, "主机")
	require.Contains(t, n.Text, "备机")
	_, err = events[1].Notification(duty.Roster{ok})
	require.ErrorIs(t, err, duty.ErrNotPending)
}

func TestT11ConcurrentRegistrationAndReplay(t *testing.T) {
	s, err := duty.NewSession("case", nil)
	require.NoError(t, err)
	type result struct {
		r   duty.Registration
		err error
	}
	results := make(chan result, 20)
	for range cap(results) {
		go func() {
			r, e := s.Register(duty.Request{ProductID: "nsag", ObjectRef: "device", Reason: "原因", Summary: "症状"}, beforeMidnight)
			results <- result{r, e}
		}()
	}
	first := <-results
	require.NoError(t, first.err)
	for i := 1; i < cap(results); i++ {
		require.Equal(t, first, <-results)
	}
	raw := encode(t, confirm(first.r))
	events, err := s.Decide(raw)
	require.NoError(t, err)
	require.Len(t, events, 1)
	events[0].Details[first.r.MatterRef] = duty.Detail{Summary: "mutated"}
	replay, err := s.Decide(raw)
	require.NoError(t, err)
	require.Equal(t, first.r.EventID, replay[0].EventID)
	require.Equal(t, "device登录失败", replay[0].Details[first.r.MatterRef].Summary)
	_, err = s.Register(duty.Request{ProductID: "ca", Reason: "late", Summary: "late"}, beforeMidnight)
	require.ErrorIs(t, err, duty.ErrClosed)
}

func TestT69QueryDoesNotRegisterAnExistingMatter(t *testing.T) {
	old := duty.Registration{CaseID: "case", ProductID: "nsag", EventID: "old", MatterRef: "old-ref", ObjectRef: "主机", Status: "unknown"}
	s, err := duty.NewSession("case", []duty.Registration{old})
	require.NoError(t, err)
	require.Empty(t, s.Lookup("ca"))
	existing := add(t, s, "nsag", "主机")
	require.Equal(t, "existing", existing.Mode)
	require.Equal(t, "unknown", existing.Status)
	require.Equal(t, old.EventID, existing.EventID)
	_, err = s.Register(duty.Request{ProductID: "nsag", MatterRef: "forged"}, beforeMidnight)
	require.ErrorIs(t, err, duty.ErrRequest)
	newOne := add(t, s, "nsag", "备机")
	require.Equal(t, "registered", newOne.Mode)
	_, err = s.Register(duty.Request{ProductID: "nsag", Summary: "通知了吗"}, beforeMidnight)
	require.ErrorIs(t, err, duty.ErrAmbiguous)
	events, err := s.Decide(encode(t, confirm(newOne)))
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, "unknown", s.Lookup("nsag")[0].Status)
}

func TestT55InvalidDecisionsBlockTheEntireAttempt(t *testing.T) {
	for _, name := range []string{"no-registration", "omit", "duplicate", "cross", "forged", "wrong-event", "wrong-product", "missing-detail", "missing-pending", "empty-cancel", "old", "extra-product", "recipient", "duplicate-key"} {
		t.Run(name, func(t *testing.T) {
			s, err := duty.NewSession("case", []duty.Registration{{CaseID: "case", ProductID: "nsag", EventID: "old", MatterRef: "old-ref", ObjectRef: "第三台", Status: "unknown"}})
			require.NoError(t, err)
			first := add(t, s, "nsag", "主机")
			second := add(t, s, "nsag", "备机")
			d := confirm(second)
			d.CancelRefs = []string{first.MatterRef}
			d.CancelReasons[first.MatterRef] = "已解决"
			switch name {
			case "no-registration":
				s, err = duty.NewSession("case", nil)
				require.NoError(t, err)
			case "omit":
				d.CancelRefs = []string{}
				d.CancelReasons = map[string]string{}
			case "duplicate":
				d.ConfirmRefs = append(d.ConfirmRefs, second.MatterRef)
			case "cross":
				d.CancelRefs = []string{second.MatterRef}
				d.CancelReasons = map[string]string{second.MatterRef: "已解决"}
			case "forged":
				d.CancelRefs = []string{"fake"}
				d.CancelReasons = map[string]string{"fake": "已解决"}
			case "wrong-event":
				d.EventID = "else"
			case "wrong-product":
				d.ProductID = "ca"
			case "missing-detail":
				d.Details = nil
			case "missing-pending":
				d.Details[second.MatterRef] = duty.Detail{Summary: "现象"}
			case "empty-cancel":
				d.CancelReasons[first.MatterRef] = " "
			case "old":
				d.CancelRefs = []string{"old-ref"}
				d.CancelReasons = map[string]string{"old-ref": "旧单"}
			}
			payload := encode(t, d)
			if name == "extra-product" {
				payload = append(payload, payload[0])
			}
			if name == "recipient" {
				payload[0] = append([]byte(`{"atUserIds":["D1"],`), payload[0][1:]...)
			}
			if name == "duplicate-key" {
				payload[0] = append([]byte(`{"confirm_refs":["fake"],`), payload[0][1:]...)
			}
			events, err := s.Decide(payload)
			require.ErrorIs(t, err, duty.ErrDecision)
			require.Empty(t, events)
			for _, m := range s.Lookup("nsag") {
				if m.Mode == "registered" {
					require.Equal(t, "blocked", m.Status)
				}
			}
			_, err = s.Decide(encode(t, confirm(second)))
			require.ErrorIs(t, err, duty.ErrDecision)
		})
	}
}
