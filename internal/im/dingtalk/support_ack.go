package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// AcknowledgeSupportMessage adds the same 收到 reaction as the Demo to a
// persisted group question. Failure is independent of answer delivery.
func (a *Adapter) AcknowledgeSupportMessage(ctx context.Context, chatID, messageID string) error {
	if chatID == "" || messageID == "" || a.clientID == "" {
		return errors.New("invalid acknowledgment target")
	}
	client := supportHTTPClient()
	token, err := a.getAccessTokenWithClient(ctx, client)
	if err != nil {
		return errors.New("acknowledgment token unavailable")
	}
	payload, err := json.Marshal(map[string]any{
		"robotCode": a.clientID, "openMsgId": messageID, "openConversationId": chatID,
		"emotionType": 2, "emotionName": "收到",
		"textEmotion": map[string]string{
			"emotionId": "2659900", "emotionName": "收到", "text": "收到", "backgroundId": "im_bg_1",
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBaseURL+"/v1.0/robot/emotion/reply", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("acknowledgment request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("acknowledgment rejected")
	}
	return nil
}
