package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/llmdlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Ask-card answers.
//
// An agent asks via the ask_user tool (internal/toolexec askUserHandler), which
// persists an ask_card attachment and ends the turn. AnswerAskCard is the other
// half: the answer becomes a USER message ("Answer to: <title>") carrying an
// ask_card_response attachment, queued at the front so the agent resumes on it
// (with tools disabled unless the request sets continue_with_tools).
// Anchoring the answer to that user message (not the agent's message the card
// sits on) is what puts it in the prompt: send-time injection only splices
// attachment content into user messages (injectTrackedContextForSend).

const (
	askCardKind         = "ask_card"
	askCardResponseKind = "ask_card_response"
)

// askCardResponseWire mirrors packages/core/src/askCard.ts AskCardResponse.
type askCardResponseWire struct {
	CardID  string                  `json:"cardId"`
	Answers []askQuestionAnswerWire `json:"answers"`
}

// askCardWire is the part of a stored ask card the answer path reads.
type askCardWire struct {
	Questions []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Type  string `json:"type"`
	} `json:"questions"`
}

// askQuestionAnswerWire mirrors AskQuestionResponse.
type askQuestionAnswerWire struct {
	QuestionID     string `json:"questionId"`
	Type           string `json:"type"`
	AdditionalText string `json:"additionalText,omitempty"`
	Choice         *struct {
		Selected []string `json:"selected"`
	} `json:"choice,omitempty"`
	File *struct {
		FileName  string `json:"fileName"`
		MimeType  string `json:"mimeType"`
		SizeBytes int64  `json:"sizeBytes"`
	} `json:"file,omitempty"`
}

// askCardResponseAttachmentID is stable per card (matches the TS
// buildAskCardResponseAttachment id), so a re-answer replaces the same row.
func askCardResponseAttachmentID(cardID string) string { return cardID + ":response" }

// synthesizeAskCardResponseContent is the provider-facing summary of an
// answer: a sentence, never the raw structured answer and never file bytes.
// Go port of packages/core/src/askCard.ts synthesizeAskCardResponseContent —
// keep the two in sync (the TS one remains for display/offline use).
func synthesizeAskCardResponseContent(card askCardWire, r askCardResponseWire) string {
	lines := make([]string, 0, len(r.Answers))
	for _, a := range r.Answers {
		title := ""
		for _, q := range card.Questions {
			if q.ID == a.QuestionID {
				title = q.Title
				break
			}
		}
		lines = append(lines, synthesizeQuestionAnswer(title, a))
	}
	return strings.Join(lines, "\n")
}

func synthesizeQuestionAnswer(title string, r askQuestionAnswerWire) string {
	var parts []string
	additional := strings.TrimSpace(r.AdditionalText)
	switch {
	case r.Type == "choice" && r.Choice != nil:
		if len(r.Choice.Selected) > 0 {
			parts = append(parts, "Selected: "+strings.Join(r.Choice.Selected, ", ")+".")
		} else {
			parts = append(parts, "No option selected.")
		}
	case r.Type == "file" && r.File != nil:
		kb := int64(math.Max(1, math.Round(float64(r.File.SizeBytes)/1024)))
		mime := r.File.MimeType
		if mime == "" {
			mime = "unknown type"
		}
		parts = append(parts, fmt.Sprintf("Uploaded file: %s (%d KB, %s).", r.File.FileName, kb, mime))
	default:
		if additional != "" {
			parts = append(parts, additional)
		} else {
			parts = append(parts, "No answer provided.")
		}
	}
	if r.Type != "text" && additional != "" {
		parts = append(parts, "Additional note: "+additional)
	}
	t := strings.TrimSpace(title)
	if t == "" {
		t = "a question"
	}
	// Plain quotes (not %q) to match the TS template literal byte-for-byte.
	return `In response to "` + t + `": ` + strings.Join(parts, " ")
}

func (s *LlmServer) AnswerAskCard(ctx context.Context, req *llmv1.AnswerAskCardRequest) (*llmv1.AnswerAskCardResponse, error) {
	if s.Attachments == nil {
		return nil, status.Error(codes.FailedPrecondition, "attachment store not configured")
	}
	if s.SessionQueue == nil {
		return nil, status.Error(codes.FailedPrecondition, "session queue persistence not configured")
	}
	sc, sid, err := s.queueSession(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}
	cardID := strings.TrimSpace(req.GetCardId())
	if cardID == "" {
		return nil, status.Error(codes.InvalidArgument, "card_id is required")
	}

	// The card must be an agent card: an ask_card the ask_user tool created
	// (it always records the tool call it came from).
	card, err := s.Attachments.Find(ctx, sc, sid, cardID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "load ask card: %v", err)
	}
	if card == nil {
		return nil, status.Errorf(codes.NotFound, "no ask card %q on this session", cardID)
	}
	if card.Kind != askCardKind || strings.TrimSpace(card.AfterToolCallID) == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "attachment %q is not an agent ask card", cardID)
	}
	// Cards stored before multi-question cards have no "questions"; upgrade
	// on read (setAskCardStatus then persists the new shape).
	upgraded, _, uerr := toolexec.UpgradeAskCardPayload(card.PayloadJSON)
	if uerr != nil {
		return nil, status.Errorf(codes.Internal, "ask card %q: undecodable payload: %v", cardID, uerr)
	}
	card.PayloadJSON = upgraded
	var cardPayload askCardWire
	if err := json.Unmarshal([]byte(card.PayloadJSON), &cardPayload); err != nil {
		return nil, status.Errorf(codes.Internal, "ask card %q: undecodable payload: %v", cardID, err)
	}
	if len(cardPayload.Questions) == 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "ask card %q has no questions", cardID)
	}

	// An old client may still send the single-answer shape.
	responseJSON, _, rerr := toolexec.UpgradeAskCardResponsePayload(req.GetResponseJson())
	if rerr != nil {
		return nil, status.Errorf(codes.InvalidArgument, "response_json: %v", rerr)
	}
	var resp askCardResponseWire
	if err := json.Unmarshal([]byte(responseJSON), &resp); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "response_json: %v", err)
	}
	if resp.CardID != cardID {
		return nil, status.Errorf(codes.InvalidArgument, "response cardId %q does not match card_id %q", resp.CardID, cardID)
	}
	// Exactly one answer per question, of the question's type.
	seen := map[string]bool{}
	for _, a := range resp.Answers {
		var qType string
		found := false
		for _, q := range cardPayload.Questions {
			if q.ID == a.QuestionID {
				qType, found = q.Type, true
				break
			}
		}
		if !found {
			return nil, status.Errorf(codes.InvalidArgument, "answer for unknown question %q", a.QuestionID)
		}
		if seen[a.QuestionID] {
			return nil, status.Errorf(codes.InvalidArgument, "duplicate answer for question %q", a.QuestionID)
		}
		seen[a.QuestionID] = true
		if a.Type != qType {
			return nil, status.Errorf(codes.InvalidArgument, "answer type %q does not match question %q type %q", a.Type, a.QuestionID, qType)
		}
	}
	for _, q := range cardPayload.Questions {
		if !seen[q.ID] {
			return nil, status.Errorf(codes.InvalidArgument, "missing answer for question %q", q.ID)
		}
	}

	answer := store.QueuedAttachment{
		ID:          askCardResponseAttachmentID(cardID),
		Kind:        askCardResponseKind,
		PayloadJSON: responseJSON,
		Content:     synthesizeAskCardResponseContent(cardPayload, resp),
	}

	// 1. Already sent: update the persisted answer in place; no new turn.
	if existing, err := s.Attachments.Find(ctx, sc, sid, answer.ID); err != nil {
		return nil, status.Errorf(codes.Internal, "load existing answer: %v", err)
	} else if existing != nil {
		if err := s.upsertAnswerRow(ctx, sc, sid, existing.AnchorMessageID, answer); err != nil {
			return nil, err
		}
		return &llmv1.AnswerAskCardResponse{UpdatedExisting: true}, nil
	}

	// 2. Still queued: replace the queued entry's answer.
	rows, err := s.SessionQueue.List(ctx, sc, sid)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list queue: %v", err)
	}
	for _, row := range rows {
		atts, aerr := row.Attachments()
		if aerr != nil {
			llmdlog.Stdout("server", llmdlog.LevelWarn, "AnswerAskCard: queue entry=%q undecodable attachments: %v", row.ID, aerr)
			continue
		}
		idx := -1
		for i, a := range atts {
			if a.ID == answer.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		atts[idx] = answer
		ok, err := s.SessionQueue.ReplacePendingAttachments(ctx, sc, sid, row.ID, atts)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "update queued answer: %v", err)
		}
		if !ok {
			// Claimed between List and here: its turn is starting and will
			// persist the old answer anchored to the entry's message. Write the
			// new one over it there instead.
			if err := s.upsertAnswerRow(ctx, sc, sid, "queued_"+row.ID, answer); err != nil {
				return nil, err
			}
			return &llmv1.AnswerAskCardResponse{UpdatedExisting: true}, nil
		}
		row.AttachmentsJSON = mustJSON(atts)
		s.announceQueueChanged(ctx, sc, sid)
		return &llmv1.AnswerAskCardResponse{Entry: queuedMessageToProto(row), UpdatedExisting: true}, nil
	}

	// 3. First answer: queue it at the front.
	titles := make([]string, 0, len(cardPayload.Questions))
	for _, q := range cardPayload.Questions {
		if t := strings.TrimSpace(q.Title); t != "" {
			titles = append(titles, t)
		}
	}
	title := strings.Join(titles, "; ")
	if title == "" {
		title = "a question"
	}

	// SAVE: no turn. The answer rides on the card until the user's next
	// message (see attachSavedAskCardAnswers).
	mode := req.GetAnswerMode()
	if mode == llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_SAVE {
		if err := s.setAskCardStatus(ctx, sc, sid, card, "saved", &answer); err != nil {
			return nil, status.Errorf(codes.Internal, "save answer: %v", err)
		}
		return &llmv1.AnswerAskCardResponse{}, nil
	}

	var opts store.QueuedTurnOptions
	if mode == llmv1.AskCardAnswerMode_ASK_CARD_ANSWER_MODE_ANSWER_LIMITED {
		opts.MaxToolRounds = int(req.GetMaxToolRounds())
		if opts.MaxToolRounds <= 0 {
			opts.MaxToolRounds = 1
		}
	}
	row, err := s.SessionQueue.EnqueueFront(ctx, sc, sid, "Answer to: "+title, []store.QueuedAttachment{answer}, opts)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "enqueue answer: %v", err)
	}
	if err := s.setAskCardStatus(ctx, sc, sid, card, "answered", nil); err != nil {
		llmdlog.Stdout("server", llmdlog.LevelWarn, "AnswerAskCard: %s session=%q card=%q mark answered failed: %v", sc.String(), sid, card.ID, err)
	}
	s.announceQueueChanged(ctx, sc, sid)
	s.kickQueueDrain(sc, sid)
	return &llmv1.AnswerAskCardResponse{Entry: queuedMessageToProto(*row)}, nil
}

// askCardSavedAnswerKey is the card payload field holding a saved (not yet
// sent) answer attachment.
const askCardSavedAnswerKey = "savedAnswer"

// setAskCardStatus rewrites the card's own payload to the given status
// ("answered" or "saved") so the stored card says where it stands (clients
// stop giving a resolved card a row; see @pyxis-llm/core
// appendAnchorlessCardMessages, which only pins "pending" cards). For "saved"
// the answer attachment is kept on the card; any other status drops it.
func (s *LlmServer) setAskCardStatus(ctx context.Context, sc serverutil.Scope, sid string, card *store.AttachmentRecord, newStatus string, saved *store.QueuedAttachment) error {
	var payload map[string]any
	if err := json.Unmarshal([]byte(card.PayloadJSON), &payload); err != nil || payload == nil {
		return fmt.Errorf("card %q payload not an object: %v", card.ID, err)
	}
	if newStatus == "saved" && saved != nil {
		payload[askCardSavedAnswerKey] = saved
	} else {
		if payload["status"] == newStatus && payload[askCardSavedAnswerKey] == nil {
			return nil
		}
		delete(payload, askCardSavedAnswerKey)
	}
	payload["status"] = newStatus
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("card %q encode payload: %w", card.ID, err)
	}
	if err := s.Attachments.Upsert(ctx, sc, sid, card.AnchorMessageID, store.AttachmentInput{
		ID: card.ID, Kind: card.Kind, PayloadJSON: string(raw), AfterToolCallID: card.AfterToolCallID, Content: card.Content,
	}); err != nil {
		return fmt.Errorf("card %q upsert: %w", card.ID, err)
	}
	frame := &llmv1.EvAttachmentUpserted{
		SessionId: sid, AttachmentId: card.ID, Kind: card.Kind, MessageId: card.AnchorMessageID, PayloadJson: string(raw),
	}
	if card.AfterToolCallID != "" {
		frame.AfterToolCallId = card.AfterToolCallID
	}
	s.announceAttachmentFrame(ctx, sc, sid, &llmv1.ConversationStreamFrame{
		Frame: &llmv1.ConversationStreamFrame_AttachmentUpserted{AttachmentUpserted: frame},
	})
	return nil
}

// attachSavedAskCardAnswers adds the session's saved ask-card answers to the
// first incoming user message (which persistIncomingAttachments then stores
// and the send-time injection splices into the prompt). It returns the ids of
// the cards the caller must mark answered with markSavedAskCardsAnswered once
// the answers are persisted; marking earlier would lose the saved answer if
// the turn failed first. It runs at ChatStream intake, which the queue drainer
// also goes through, so a typed message and a queued one behave the same.
func (s *LlmServer) attachSavedAskCardAnswers(ctx context.Context, sc serverutil.Scope, sid string, incoming []*llmv1.Message) []string {
	if s.Attachments == nil || sc.TenantID == "" || strings.TrimSpace(sid) == "" {
		return nil
	}
	var target *llmv1.Message
	for _, m := range incoming {
		if m.GetRole() == "user" && strings.TrimSpace(m.GetId()) != "" {
			target = m
			break
		}
	}
	if target == nil {
		return nil
	}
	// Only rows that mention a saved answer can be saved cards.
	rows, err := s.Attachments.LoadRowsContaining(ctx, sc, sid, "savedAnswer")
	if err != nil {
		llmdlog.Stdout("server", llmdlog.LevelWarn, "ChatStream: load saved ask answers failed: %s session=%q: %v", sc.String(), sid, err)
		return nil
	}
	var cardIDs []string
	for _, row := range rows {
		var c struct {
			ID          string `json:"id"`
			Kind        string `json:"kind"`
			PayloadJSON string `json:"payload_json"`
		}
		if json.Unmarshal([]byte(row.Content), &c) != nil || c.Kind != askCardKind {
			continue
		}
		var p struct {
			Status      string                  `json:"status"`
			SavedAnswer *store.QueuedAttachment `json:"savedAnswer"`
		}
		if json.Unmarshal([]byte(c.PayloadJSON), &p) != nil || p.Status != "saved" || p.SavedAnswer == nil {
			continue
		}
		dup := false
		for _, a := range target.GetAttachments() {
			if a.GetId() == p.SavedAnswer.ID {
				dup = true
			}
		}
		if !dup {
			target.Attachments = append(target.Attachments, &llmv1.MessageAttachment{
				Id: p.SavedAnswer.ID, Kind: p.SavedAnswer.Kind, PayloadJson: p.SavedAnswer.PayloadJSON, Content: p.SavedAnswer.Content,
			})
		}
		cardIDs = append(cardIDs, c.ID)
	}
	return cardIDs
}

// markSavedAskCardsAnswered marks the cards returned by attachSavedAskCardAnswers
// answered. Call it after persistIncomingAttachments stored the answers.
func (s *LlmServer) markSavedAskCardsAnswered(ctx context.Context, sc serverutil.Scope, sid string, cardIDs []string) {
	for _, id := range cardIDs {
		card, ferr := s.Attachments.Find(ctx, sc, sid, id)
		if ferr != nil || card == nil {
			llmdlog.Stdout("server", llmdlog.LevelWarn, "ChatStream: reload saved ask card failed: %s session=%q card=%q: %v", sc.String(), sid, id, ferr)
			continue
		}
		if err := s.setAskCardStatus(ctx, sc, sid, card, "answered", nil); err != nil {
			llmdlog.Stdout("server", llmdlog.LevelWarn, "ChatStream: mark saved ask card answered failed: %s session=%q card=%q: %v", sc.String(), sid, id, err)
		}
	}
}

// upsertAnswerRow writes the answer attachment anchored to anchor and tells
// every window.
func (s *LlmServer) upsertAnswerRow(ctx context.Context, sc serverutil.Scope, sid, anchor string, a store.QueuedAttachment) error {
	if err := s.Attachments.Upsert(ctx, sc, sid, anchor, store.AttachmentInput{
		ID: a.ID, Kind: a.Kind, PayloadJSON: a.PayloadJSON, Content: a.Content,
	}); err != nil {
		return attachmentStoreErr(err)
	}
	s.announceAttachmentFrame(ctx, sc, sid, &llmv1.ConversationStreamFrame{
		Frame: &llmv1.ConversationStreamFrame_AttachmentUpserted{
			AttachmentUpserted: &llmv1.EvAttachmentUpserted{
				SessionId: sid, AttachmentId: a.ID, Kind: a.Kind, MessageId: anchor, PayloadJson: a.PayloadJSON,
			},
		},
	})
	return nil
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		llmdlog.Stdout("server", llmdlog.LevelWarn, "AnswerAskCard: encode attachments: %v", err)
		return ""
	}
	return string(b)
}
