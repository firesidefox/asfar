package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/im/dingtalk"
)

func (o options) request(d aftersales.Delivery) dingtalk.SupportDelivery {
	req := dingtalk.SupportDelivery{
		Webhook: d.Webhook, WebhookExpiry: d.Expiry, Text: groupMarkdown(d),
		AtUserIDs: d.AtUserIDs, MediaIDs: d.MediaIDs, MaxBytes: o.maxBytes, MaxMentions: o.maxMentions,
		MentionAfterText: d.ProductID != "",
	}
	if d.CollaborationTarget != "" {
		req.CollaborationTarget, req.CollaborationUsers = d.CollaborationTarget, d.CollaborationUsers
	} else if d.ProductID == "" && d.ReplyToUserID != "" {
		req.AtUserIDs = []string{d.ReplyToUserID}
	} else if d.ReplyToUserID != "" && (len(req.AtUserIDs) < req.MaxMentions || slices.Contains(req.AtUserIDs, d.ReplyToUserID)) {
		// A full verified roster takes precedence when the channel has no
		// remaining mention slots. Never replace a developer with the asker.
		req.ReplyToUserID = d.ReplyToUserID
	}
	req.Title = groupTitle(req.Text)
	if d.Composed && utf8.ValidString(d.Text) && req.ValidatePayload() != nil {
		req.Text = composedMarkdown(d, true)
		req.Title = groupTitle(req.Text)
	}
	return req
}

func (o options) validateDelivery(d aftersales.Delivery) error {
	if len(d.Images) != 0 && o.publishedImages == "" && o.gitImageRepo == "" || len(d.MediaIDs) != 0 && len(d.MediaIDs) != len(d.Images) {
		return aftersales.ErrImageUnsupported
	}
	if (len(d.AtUserIDs) > 0) != (d.ProductID != "") {
		return errors.New("invalid_roster")
	}
	return o.request(d).ValidatePayload()
}

func (o options) prepareImages(upload func(context.Context, [][]byte) ([]string, error)) func(context.Context, aftersales.Delivery) ([]string, error) {
	return func(ctx context.Context, d aftersales.Delivery) ([]string, error) {
		if err := o.request(d).ValidateWebhook(); err != nil {
			return nil, aftersales.ErrInvalidWebhook
		}
		return upload(ctx, d.Images)
	}
}

func (o options) sender(post func(context.Context, dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error)) aftersales.Sender {
	return func(ctx context.Context, d aftersales.Delivery) aftersales.Confirmation {
		if len(d.Images) != len(d.MediaIDs) {
			return aftersales.Confirmation{Status: "blocked", Reason: "image_unsupported"}
		}
		if err := o.validateDelivery(d); err != nil {
			if errors.Is(err, aftersales.ErrImageUnsupported) {
				return aftersales.Confirmation{Status: "blocked", Reason: "image_unsupported"}
			}
			return aftersales.Confirmation{Status: "blocked", Reason: "message_limit"}
		}
		r, err := post(ctx, o.request(d))
		switch {
		case errors.Is(err, dingtalk.ErrSupportWebhook):
			return aftersales.Confirmation{Status: "blocked", Reason: "invalid_webhook"}
		case r.Status == "sent" && err == nil:
			return aftersales.Confirmation{Status: "sent", MessageID: r.MessageID}
		case r.Status == "failed":
			return aftersales.Confirmation{Status: "failed", Reason: "channel_rejected"}
		default:
			return aftersales.Confirmation{Status: "unknown", Reason: "receipt_unknown"}
		}
	}
}

// Enable only on a pilot channel restricted to sanitized screenshots. The
// service applies its own format, pixel and metadata checks before staging.
func (o options) imageResolver() func(context.Context, string) ([]byte, error) {
	if !o.images {
		return nil
	}
	adapter := dingtalk.NewAdapter(o.bot, o.secret, "")
	return func(ctx context.Context, code string) ([]byte, error) {
		stream, _, err := adapter.DownloadFile(ctx, &im.IncomingMessage{FileKey: code})
		if err != nil {
			return nil, errors.New("image_download_failed")
		}
		defer stream.Close()
		data, err := io.ReadAll(io.LimitReader(stream, (5<<20)+1))
		if err != nil || len(data) > 5<<20 {
			return nil, errors.New("image_unavailable")
		}
		return data, nil
	}
}
