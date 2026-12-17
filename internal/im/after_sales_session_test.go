package im

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUserSessionIsBoundToChannel(t *testing.T) {
	s := newResolutionService(t)
	msg := &IncomingMessage{Platform: PlatformDingtalk, UserID: "same-member", ChatID: "group"}
	resolve := func(channel string) *ChannelSession {
		t.Helper()
		cs, err := s.resolveSession(context.Background(), msg, 1, "after-sales", channel, "user")
		require.NoError(t, err)
		require.Equal(t, channel, cs.IMChannelID)
		return cs
	}
	a := resolve("bot-A")
	var winner *ChannelSession
	s.sessionService.(*resolutionSessionService).afterCreate = func() { winner = resolve("bot-B") }
	b := resolve("bot-B")
	require.NotNil(t, winner)
	require.Equal(t, winner.ID, b.ID)
	require.NotEqual(t, a.SessionID, b.SessionID)
	require.Equal(t, a.SessionID, resolve("bot-A").SessionID)
	require.Equal(t, b.SessionID, resolve("bot-B").SessionID)
}
