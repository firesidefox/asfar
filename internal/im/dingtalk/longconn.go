package dingtalk

import (
	"context"
	"errors"
	"log"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	dtsdk "github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/im"
	"github.com/firesidefox/asfar/internal/logger"
)

// MessageHandler is called when an IM message is received via stream connection.
type MessageHandler func(ctx context.Context, msg *im.IncomingMessage) error

// LongConnClient manages a DingTalk Stream mode connection.
type LongConnClient struct {
	clientID     string
	clientSecret string
	handler      MessageHandler
	streamClient *dtsdk.StreamClient
}

func newStreamClient(clientID, clientSecret string) *LongConnClient {
	cli := dtsdk.NewStreamClient(
		dtsdk.WithAppCredential(&dtsdk.AppCredentialConfig{
			ClientId:     clientID,
			ClientSecret: clientSecret,
		}),
	)

	return &LongConnClient{
		clientID:     clientID,
		clientSecret: clientSecret,
		streamClient: cli,
	}
}

// NewLongConnClient creates a DingTalk stream client.
func NewLongConnClient(clientID, clientSecret string, handler MessageHandler) *LongConnClient {
	c := newStreamClient(clientID, clientSecret)
	c.handler = handler
	c.streamClient.RegisterChatBotCallbackRouter(c.onChatBotMessage)
	return c
}

// NewSupportLongConnClient installs the raw after-sales route instead of
// the ordinary IM callback. The receiver must bind its channel and connection
// revision, and return nil only after its inbox transaction commits.
func NewSupportLongConnClient(clientID, clientSecret, corpID string,
	receive func(context.Context, ingress.Message) error,
) *LongConnClient {
	c := newStreamClient(clientID, clientSecret)
	c.streamClient.RegisterCallbackRouter(payload.BotMessageCallbackTopic,
		func(ctx context.Context, frame *payload.DataFrame) (*payload.DataFrameResponse, error) {
			// Keep pre-inbox decisions visible without logging frame data,
			// credentials, message identifiers or SDK error text.
			log.Print("support_ingress outcome=received")
			msg, err := ParseSupportMessage([]byte(frame.Data), corpID)
			if err != nil {
				if errors.Is(err, ErrSupportIdentity) {
					log.Print("support_ingress outcome=invalid_identity")
				} else {
					log.Print("support_ingress outcome=invalid_message")
				}
				return nil, err
			}
			if clientID == "" || (msg.RobotCode != "" && msg.RobotCode != clientID) {
				log.Print("support_ingress outcome=wrong_bot")
				return nil, ErrSupportMessage
			}
			if !msg.Mentioned && !msg.ReplyToBot {
				log.Print("support_ingress outcome=no_trigger")
				return payload.NewSuccessDataFrameResponse(), nil
			}
			msg.RobotCode = clientID
			if receive == nil || receive(ctx, msg) != nil {
				// The SDK echoes the returned error to the peer. Keep storage
				// errors and identifiers out of both ACKs and application logs.
				logger.Errorf(ctx, "[DingTalk] Support inbox commit failed")
				return nil, errors.New("support inbox commit failed")
			}
			return payload.NewSuccessDataFrameResponse(), nil
		})
	return c
}

// Start establishes the stream connection. The underlying SDK's Start is
// non-blocking: it dials the websocket, spawns its internal read/reconnect
// loops, and returns once the connection is established (or the attempt fails).
func (c *LongConnClient) Start(ctx context.Context) error {
	logger.Infof(ctx, "[IM] DingTalk Stream connecting...")
	return c.streamClient.Start(ctx)
}

// Close cancels the SDK lifecycle and closes the socket under its own lock.
// Writing AutoReconnect here races with the SDK's disconnect handler.
func (c *LongConnClient) Close() {
	c.streamClient.Close()
}

func (c *LongConnClient) onChatBotMessage(ctx context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
	incoming := streamToIncoming(data, c.clientID)

	if err := c.handler(ctx, incoming); err != nil {
		logger.Errorf(ctx, "[DingTalk] Handle message error: %v", err)
	}

	return nil, nil
}
