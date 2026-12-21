package chathistory

import (
	"context"
	"encoding/json"
	"testing"
)

func TestMemoryStoreConversationLifecycle(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	if err := store.AppendMessage(ctx, "tenant_a", "user_1", "conv_1", "user", "Show my open orders", nil); err != nil {
		t.Fatal(err)
	}
	blocks := json.RawMessage(`[{"type":"table","props":{"rows":[{"name":"SO0001"}]}}]`)
	if err := store.AppendMessage(ctx, "tenant_a", "user_1", "conv_1", "assistant", "Here are your orders.", blocks); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessage(ctx, "tenant_a", "user_1", "conv_2", "user", "Show vendors", nil); err != nil {
		t.Fatal(err)
	}

	list, err := store.ListConversations(ctx, "tenant_a", "user_1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 conversations, got %d", len(list))
	}

	msgs, err := store.GetMessages(ctx, "tenant_a", "user_1", "conv_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Fatalf("unexpected messages: %#v", msgs)
	}
	if string(msgs[0].Blocks) != "[]" {
		t.Fatalf("user blocks = %s, want []", msgs[0].Blocks)
	}
	if string(msgs[1].Blocks) != string(blocks) {
		t.Fatalf("assistant blocks = %s, want %s", msgs[1].Blocks, blocks)
	}
	if list[0].Title == "" || list[0].Title == "New conversation" {
		t.Fatalf("expected a title, got %q", list[0].Title)
	}

	if _, err := store.GetMessages(ctx, "tenant_a", "user_2", "conv_1"); err != ErrNotFound {
		t.Fatalf("cross-user read err = %v, want ErrNotFound", err)
	}
	if err := store.DeleteConversation(ctx, "tenant_a", "user_1", "conv_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetMessages(ctx, "tenant_a", "user_1", "conv_1"); err != ErrNotFound {
		t.Fatalf("deleted conversation err = %v, want ErrNotFound", err)
	}
}
