package agentsapiruntime

import "context"

func (b *Bridge) postRunNotice(ctx context.Context, r *run, kind, key, content string) error {
	message := map[string]any{
		"type": kind, "content": content, "seq": r.Seq + 1, "idempotency_key": "agents-api:run:" + key,
	}
	if err := b.taskCall(ctx, r, "/messages", map[string]any{"messages": []map[string]any{message}}, nil); err != nil {
		return err
	}
	r.Seq++
	return nil
}
