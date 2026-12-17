package im

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func newSupportTestChannel(t *testing.T) (*Service, *IMChannel) {
	t.Helper()
	t.Setenv("SYSTEM_AES_KEY", testIMKeyA)
	svc := newLifecycleTestService(newLifecycleTestDB(t), nil, "support")
	t.Cleanup(svc.Stop)
	ch := &IMChannel{
		TenantID: 1, AgentID: "agent", Platform: "dingtalk", Scenario: "after_sales",
		Enabled: true, Mode: "websocket", SessionMode: "user", KnowledgeBaseID: "legacy-kb",
		Credentials: Credentials(`{"client_id":"app","client_secret":"first"}`),
	}
	require.NoError(t, svc.CreateChannel(ch))
	return svc, ch
}

func TestSupportChannelCannotUseNativeIntake(t *testing.T) {
	svc, ch := newSupportTestChannel(t)
	counters := new(lifecycleFactoryCounters)
	svc.RegisterAdapterFactory(ch.Platform, counters.factory())
	require.Error(t, svc.StartChannel(ch))
	require.Error(t, svc.startChannelInternal(ch, counters.factory()), "leader takeover")
	_, _, err := svc.EnsureChannelAdapter(ch.ID)
	require.Error(t, err)
	msg := &IncomingMessage{Platform: PlatformDingtalk, MessageID: "one", Content: "/clear"}
	require.Error(t, svc.HandleMessage(context.Background(), msg, ch.ID))
	_, deduped := svc.processedMsgs.Load(msg.MessageID)
	require.False(t, deduped, "native dedup must not consume support events")
	require.Zero(t, counters.starts.Load())
}

func TestSupportChannelChangeRetiresNativeCallback(t *testing.T) {
	svc, ch := newSupportTestChannel(t)
	require.NoError(t, svc.db.Model(ch).UpdateColumn("scenario", "").Error)
	ch.Scenario = ""
	var callback func(context.Context, *IncomingMessage) error
	svc.RegisterAdapterFactory(ch.Platform, func(_ context.Context, _ *IMChannel, handle func(context.Context, *IncomingMessage) error) (Adapter, context.CancelFunc, error) {
		callback = handle
		return &lifecycleTestAdapter{}, nil, nil
	})
	require.NoError(t, svc.StartChannel(ch))
	first := callback
	require.NoError(t, svc.StartChannel(ch))
	msg := &IncomingMessage{Platform: PlatformDingtalk, MessageID: "late", Content: "/clear"}
	require.Error(t, first(context.Background(), msg), "old connection must not use the new adapter")
	// The local replica has not yet received the config invalidation.
	require.NoError(t, svc.db.Model(ch).UpdateColumn("scenario", "after_sales").Error)
	require.Error(t, callback(context.Background(), msg))
	_, deduped := svc.processedMsgs.Load(msg.MessageID)
	require.False(t, deduped)
	svc.reloadChannelFromDB(ch.ID, "changed scenario")
	_, _, running := svc.GetChannelAdapter(ch.ID)
	require.False(t, running)
	require.Error(t, svc.StartChannel(ch), "stale config cannot restart a native adapter")
}

func TestSupportChannelRejectsAppOrScenarioOverride(t *testing.T) {
	svc, original := newSupportTestChannel(t)
	for name, mutate := range map[string]func(*IMChannel){
		"different app": func(ch *IMChannel) {
			ch.Credentials = Credentials(`{"client_id":"other","client_secret":"second"}`)
			ch.BotIdentity = "dingtalk:other"
		},
		"native scenario": func(ch *IMChannel) { ch.Scenario = "" },
		"thread":          func(ch *IMChannel) { ch.SessionMode = "thread" },
		"empty mode":      func(ch *IMChannel) { ch.Mode = "" },
		"webhook":         func(ch *IMChannel) { ch.Mode = "webhook" },
	} {
		t.Run(name, func(t *testing.T) {
			ch := *original
			mutate(&ch)
			require.Error(t, svc.UpdateChannelMetadata(&ch, true))
			require.Error(t, svc.UpdateChannel(&ch))
		})
	}
	stored, err := svc.GetChannelByID(original.ID)
	require.NoError(t, err)
	require.Equal(t, "dingtalk:app", stored.BotIdentity)
	require.Equal(t, "after_sales", stored.Scenario)
	require.Equal(t, "user", stored.SessionMode)
}

func TestSupportChannelRotationAndRebinding(t *testing.T) {
	svc, ch := newSupportTestChannel(t)
	initial := *ch
	ch.Credentials = Credentials(`{"client_id":"app","client_secret":"second"}`)
	require.NoError(t, svc.UpdateChannel(ch))
	require.Equal(t, initial.BindingRevision, ch.BindingRevision)
	require.Equal(t, initial.ConnectionEpoch+1, ch.ConnectionEpoch)
	initial.AgentID = "stale"
	require.Error(t, svc.UpdateChannelMetadata(&initial, false))

	ch.AgentID = "another"
	require.NoError(t, svc.UpdateChannelMetadata(ch, false))
	ch.AgentID = "agent"
	require.NoError(t, svc.UpdateChannel(ch))
	reloaded, err := svc.GetChannelByID(ch.ID)
	require.NoError(t, err)
	require.Equal(t, initial.BindingRevision+2, reloaded.BindingRevision)
	require.Equal(t, initial.ConnectionEpoch+3, reloaded.ConnectionEpoch)
	require.Equal(t, "agent", reloaded.AgentID)

	off, err := svc.ToggleChannel(ch.ID, ch.TenantID)
	require.NoError(t, err)
	require.False(t, off.Enabled)
	require.Greater(t, off.BindingRevision, reloaded.BindingRevision)
	require.Greater(t, off.ConnectionEpoch, reloaded.ConnectionEpoch)
}
