package server

import (
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const pickDBCard = `{"id":"card1","questions":[{"id":"q1","title":"Pick DB","text":"","type":"choice","allowAdditionalText":false,"choice":{"choices":["Postgres","MySQL"],"allowMultiple":false}}],"status":"pending"}`

func choiceAnswer(cardID string, selected ...string) string {
	q := make([]string, len(selected))
	for i, s := range selected {
		q[i] = `"` + s + `"`
	}
	return `{"cardId":"` + cardID + `","answers":[{"questionId":"q1","type":"choice","choice":{"selected":[` + strings.Join(q, ",") + `]}}]}`
}

func seedPickDB(t *testing.T, e *drainEnv) *store.ChatAttachmentRepo {
	t.Helper()
	attRepo := store.NewChatAttachmentRepo(e.db)
	e.impl.Attachments = attRepo
	if err := attRepo.Upsert(e.ctx, testScope, drainSessionID, "call_1", store.AttachmentInput{
		ID: "card1", Kind: "ask_card", AfterToolCallID: "call_1", PayloadJSON: pickDBCard,
	}); err != nil {
		t.Fatal(err)
	}
	return attRepo
}

func TestAnswerAskCard_queuesFrontThenUpdatesQueuedThenUpdatesSent(t *testing.T) {
	e := newDrainEnv(t)
	attRepo := seedPickDB(t, e)

	e.setPaused(t, true)
	e.enqueue(t, "something I queued earlier")

	res, err := e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{
		SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "MySQL"),
		AnswerMode: llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_ANSWER,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetUpdatedExisting() || res.GetEntry() == nil {
		t.Fatalf("first answer should queue a new entry, got %+v", res)
	}
	if res.GetEntry().GetTurnOptions().GetMaxToolRounds() != 0 || res.GetEntry().GetTurnOptions().GetDisableTools() {
		t.Fatalf("ANSWER must queue with no limit, got %+v", res.GetEntry().GetTurnOptions())
	}
	if q := e.queued(t); len(q) != 2 || q[0] != "Answer to: Pick DB" {
		t.Fatalf("answer should be at the front of the queue, got %v", q)
	}
	resolved, err := attRepo.Find(e.ctx, testScope, drainSessionID, "card1")
	if err != nil || resolved == nil {
		t.Fatalf("card lookup: %v %v", resolved, err)
	}
	if !strings.Contains(resolved.PayloadJSON, `"status":"answered"`) || !strings.Contains(resolved.PayloadJSON, `"title":"Pick DB"`) {
		t.Fatalf("card not marked answered (or payload lost): %s", resolved.PayloadJSON)
	}
	if resolved.AfterToolCallID != "call_1" || resolved.AnchorMessageID != "call_1" {
		t.Fatalf("card lost its anchor/tool call: %+v", resolved)
	}

	// Re-answer while still queued: same entry, new answer, nothing added.
	res, err = e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "Postgres")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.GetUpdatedExisting() {
		t.Fatalf("re-answer while queued should update, got %+v", res)
	}
	lq, err := e.impl.ListQueue(e.ctx, &llmv1.ListQueueRequest{SessionId: drainSessionID})
	if err != nil {
		t.Fatal(err)
	}
	if len(lq.GetQueue()) != 2 {
		t.Fatalf("re-answer must not add an entry, queue=%v", e.queued(t))
	}
	head := lq.GetQueue()[0]
	if atts := head.GetAttachments(); len(atts) != 1 || !strings.Contains(atts[0].GetContent(), "Selected: Postgres.") {
		t.Fatalf("queued answer not replaced: %+v", head.GetAttachments())
	}

	// Drain: the answer runs first, persisted on its own user message.
	e.setPaused(t, false)
	e.settle(t)
	if got := e.userTurns(); len(got) != 2 || got[0] != "Answer to: Pick DB" {
		t.Fatalf("want the answer turn first, got %v", got)
	}
	sent, err := attRepo.Find(e.ctx, testScope, drainSessionID, "card1:response")
	if err != nil || sent == nil {
		t.Fatalf("answer not persisted: %v %v", sent, err)
	}
	if sent.AnchorMessageID != "queued_"+head.GetId() {
		t.Fatalf("answer anchored to %q, want the answer's user message %q", sent.AnchorMessageID, "queued_"+head.GetId())
	}
	if want := `In response to "Pick DB": Selected: Postgres.`; sent.Content != want {
		t.Fatalf("summary = %q, want %q", sent.Content, want)
	}

	// Re-answer after it was sent: updated in place, no new turn queued.
	res, err = e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "MySQL")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.GetUpdatedExisting() || res.Entry != nil {
		t.Fatalf("re-answer after send should update in place, got %+v", res)
	}
	if q := e.queued(t); len(q) != 0 {
		t.Fatalf("re-answer after send must not queue anything, got %v", q)
	}
	sent, err = attRepo.Find(e.ctx, testScope, drainSessionID, "card1:response")
	if err != nil || sent == nil || !strings.Contains(sent.Content, "Selected: MySQL.") || sent.AnchorMessageID != "queued_"+head.GetId() {
		t.Fatalf("in-place update wrong: %+v %v", sent, err)
	}
}

func TestAnswerAskCard_limitedDefaultsToOneRound(t *testing.T) {
	e := newDrainEnv(t)
	seedPickDB(t, e)
	e.setPaused(t, true)

	res, err := e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{
		SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "MySQL"),
		AnswerMode: llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_ANSWER_LIMITED,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.GetEntry().GetTurnOptions().GetMaxToolRounds(); got != 1 {
		t.Fatalf("limited default MaxToolRounds = %d, want 1", got)
	}
	if res.GetEntry().GetTurnOptions().GetDisableTools() {
		t.Fatal("limited answer must not disable tools")
	}
	lq, err := e.impl.ListQueue(e.ctx, &llmv1.ListQueueRequest{SessionId: drainSessionID})
	if err != nil {
		t.Fatal(err)
	}
	if len(lq.GetQueue()) != 1 || lq.GetQueue()[0].GetTurnOptions().GetMaxToolRounds() != 1 {
		t.Fatalf("queued row should carry MaxToolRounds 1, got %+v", lq.GetQueue())
	}
}

func TestAnswerAskCard_limitedSelectorValueIsQueued(t *testing.T) {
	e := newDrainEnv(t)
	seedPickDB(t, e)
	e.setPaused(t, true)

	res, err := e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{
		SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "MySQL"),
		AnswerMode: llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_ANSWER_LIMITED, MaxToolRounds: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.GetEntry().GetTurnOptions().GetMaxToolRounds(); got != 3 {
		t.Fatalf("MaxToolRounds = %d, want 3", got)
	}
}

func TestAnswerAskCard_saveStartsNoTurnAndAttachesToNextMessage(t *testing.T) {
	e := newDrainEnv(t)
	attRepo := seedPickDB(t, e)

	res, err := e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{
		SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "MySQL"),
		AnswerMode: llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_SAVE,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetEntry() != nil {
		t.Fatalf("save must not queue an entry, got %+v", res)
	}
	e.settle(t)
	if q := e.queued(t); len(q) != 0 {
		t.Fatalf("save must queue nothing, got %v", q)
	}
	if got := e.userTurns(); len(got) != 0 {
		t.Fatalf("save must start no turn, got %v", got)
	}
	card, err := attRepo.Find(e.ctx, testScope, drainSessionID, "card1")
	if err != nil || card == nil || !strings.Contains(card.PayloadJSON, `"status":"saved"`) {
		t.Fatalf("card should be saved: %+v %v", card, err)
	}
	if sent, _ := attRepo.Find(e.ctx, testScope, drainSessionID, "card1:response"); sent != nil {
		t.Fatalf("saved answer must not be persisted as sent yet: %+v", sent)
	}

	// The next user message carries the saved answer.
	e.enqueue(t, "next message")
	e.settle(t)
	if got := e.userTurns(); len(got) != 1 || got[0] != "next message" {
		t.Fatalf("want the next message's turn, got %v", got)
	}
	sent, err := attRepo.Find(e.ctx, testScope, drainSessionID, "card1:response")
	if err != nil || sent == nil {
		t.Fatalf("saved answer not attached to the next message: %v %v", sent, err)
	}
	if !strings.HasPrefix(sent.AnchorMessageID, "queued_") || !strings.Contains(sent.Content, "Selected: MySQL.") {
		t.Fatalf("unexpected attached answer: %+v", sent)
	}
	card, err = attRepo.Find(e.ctx, testScope, drainSessionID, "card1")
	if err != nil || card == nil || !strings.Contains(card.PayloadJSON, `"status":"answered"`) || strings.Contains(card.PayloadJSON, "savedAnswer") {
		t.Fatalf("card should be answered with the saved answer cleared: %+v %v", card, err)
	}
}

// A turn that fails before the answers are stored never calls
// markSavedAskCardsAnswered, so the card must still hold its saved answer;
// marking after storage turns it answered.
func TestSavedAskCard_markedAnsweredOnlyAfterStorage(t *testing.T) {
	e := newDrainEnv(t)
	attRepo := seedPickDB(t, e)
	if _, err := e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{
		SessionId: drainSessionID, CardId: "card1", ResponseJson: choiceAnswer("card1", "MySQL"),
		AnswerMode: llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_SAVE,
	}); err != nil {
		t.Fatal(err)
	}
	msg := &llmv1.Message{Id: "u1", Role: "user"}
	ids := e.impl.attachSavedAskCardAnswers(e.ctx, testScope, drainSessionID, []*llmv1.Message{msg})
	if len(ids) != 1 || ids[0] != "card1" {
		t.Fatalf("card ids = %v, want [card1]", ids)
	}
	if len(msg.GetAttachments()) != 1 {
		t.Fatalf("saved answer not attached: %+v", msg.GetAttachments())
	}
	// Turn fails here: nothing marks the card.
	card, err := attRepo.Find(e.ctx, testScope, drainSessionID, "card1")
	if err != nil || card == nil || !strings.Contains(card.PayloadJSON, `"status":"saved"`) || !strings.Contains(card.PayloadJSON, "savedAnswer") {
		t.Fatalf("card must stay saved until storage: %+v %v", card, err)
	}
	// Turn succeeds: answers stored, then marked.
	e.impl.markSavedAskCardsAnswered(e.ctx, testScope, drainSessionID, ids)
	card, err = attRepo.Find(e.ctx, testScope, drainSessionID, "card1")
	if err != nil || card == nil || !strings.Contains(card.PayloadJSON, `"status":"answered"`) || strings.Contains(card.PayloadJSON, "savedAnswer") {
		t.Fatalf("card should be answered: %+v %v", card, err)
	}
}

func TestAnswerAskCard_rejectsNonAgentAndMismatchedAnswers(t *testing.T) {
	e := newDrainEnv(t)
	attRepo := store.NewChatAttachmentRepo(e.db)
	e.impl.Attachments = attRepo
	if err := attRepo.Upsert(e.ctx, testScope, drainSessionID, "m1", store.AttachmentInput{
		ID: "hostcard", Kind: "ask_card", PayloadJSON: `{"id":"hostcard","questions":[{"id":"q1","title":"x","type":"text"}]}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := attRepo.Upsert(e.ctx, testScope, drainSessionID, "call_2", store.AttachmentInput{
		ID: "card2", Kind: "ask_card", AfterToolCallID: "call_2", PayloadJSON: `{"id":"card2","questions":[{"id":"q1","title":"y","type":"text"}]}`,
	}); err != nil {
		t.Fatal(err)
	}
	textAns := func(card string) string {
		return `{"cardId":"` + card + `","answers":[{"questionId":"q1","type":"text","additionalText":"hi"}]}`
	}
	cases := []struct {
		name string
		req  *llmv1.AnswerAskCardRequest
		code codes.Code
	}{
		{"unknown card", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "nope", ResponseJson: textAns("nope")}, codes.NotFound},
		{"host card", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "hostcard", ResponseJson: textAns("hostcard")}, codes.FailedPrecondition},
		{"wrong cardId", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card2", ResponseJson: textAns("other")}, codes.InvalidArgument},
		{"wrong type", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card2", ResponseJson: choiceAnswer("card2", "a")}, codes.InvalidArgument},
		{"unknown question", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card2", ResponseJson: `{"cardId":"card2","answers":[{"questionId":"zz","type":"text"}]}`}, codes.InvalidArgument},
		{"missing answer", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card2", ResponseJson: `{"cardId":"card2","answers":[]}`}, codes.InvalidArgument},
		{"bad json", &llmv1.AnswerAskCardRequest{SessionId: drainSessionID, CardId: "card2", ResponseJson: `{`}, codes.InvalidArgument},
	}
	for _, c := range cases {
		_, err := e.impl.AnswerAskCard(e.ctx, c.req)
		if status.Code(err) != c.code {
			t.Errorf("%s: code=%v (%v), want %v", c.name, status.Code(err), err, c.code)
		}
	}
	if q := e.queued(t); len(q) != 0 {
		t.Fatalf("rejected answers must not queue anything, got %v", q)
	}
}

// A card stored in the old single-question shape (top-level title/type/choice)
// can still be answered, with either answer shape, and is rewritten to the
// new shape.
func TestAnswerAskCard_oldSingleQuestionSchemaUpgrades(t *testing.T) {
	const oldCard = `{"id":"old1","title":"Pick DB","text":"","type":"choice","allowAdditionalText":false,"choice":{"choices":["Postgres","MySQL"],"allowMultiple":false},"status":"pending"}`
	for name, resp := range map[string]string{
		"new answer shape": `{"cardId":"old1","answers":[{"questionId":"old1","type":"choice","choice":{"selected":["MySQL"]}}]}`,
		"old answer shape": `{"cardId":"old1","type":"choice","choice":{"selected":["MySQL"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newDrainEnv(t)
			attRepo := store.NewChatAttachmentRepo(e.db)
			e.impl.Attachments = attRepo
			if err := attRepo.Upsert(e.ctx, testScope, drainSessionID, "call_1", store.AttachmentInput{
				ID: "old1", Kind: "ask_card", AfterToolCallID: "call_1", PayloadJSON: oldCard,
			}); err != nil {
				t.Fatal(err)
			}
			e.setPaused(t, true)
			if _, err := e.impl.AnswerAskCard(e.ctx, &llmv1.AnswerAskCardRequest{
				SessionId: drainSessionID, CardId: "old1", ResponseJson: resp,
				AnswerMode: llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_ANSWER,
			}); err != nil {
				t.Fatalf("old-shape card must be answerable: %v", err)
			}
			if q := e.queued(t); len(q) != 1 || q[0] != "Answer to: Pick DB" {
				t.Fatalf("queue = %v", q)
			}
			card, err := attRepo.Find(e.ctx, testScope, drainSessionID, "old1")
			if err != nil || card == nil {
				t.Fatalf("card lookup: %v %v", card, err)
			}
			if !strings.Contains(card.PayloadJSON, `"questions"`) || !strings.Contains(card.PayloadJSON, `"answered"`) {
				t.Fatalf("card not upgraded: %s", card.PayloadJSON)
			}
		})
	}
}
