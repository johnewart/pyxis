package toolexec

import (
	"encoding/json"
	"fmt"
)

// UpgradeAskCardPayload converts a stored ask_card payload written before ask
// cards held several questions into the current shape. The old shape had
// top-level title/text/type/allowAdditionalText/choice/file and no
// "questions"; it becomes a card with one question whose id is the card id
// (so the id is stable across reads). A payload that already has "questions"
// is returned unchanged. The bool reports whether a conversion happened.
func UpgradeAskCardPayload(raw string) (string, bool, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "", false, fmt.Errorf("ask card payload: %w", err)
	}
	if _, ok := m["questions"]; ok {
		return raw, false, nil
	}
	if _, ok := m["type"]; !ok {
		return raw, false, nil
	}
	q := map[string]json.RawMessage{}
	if id, ok := m["id"]; ok {
		q["id"] = id
	}
	for _, k := range []string{"title", "text", "type", "allowAdditionalText", "choice", "file"} {
		if v, ok := m[k]; ok {
			q[k] = v
			delete(m, k)
		}
	}
	qb, err := json.Marshal(q)
	if err != nil {
		return "", false, fmt.Errorf("encode upgraded question: %w", err)
	}
	m["questions"] = json.RawMessage("[" + string(qb) + "]")
	out, err := json.Marshal(m)
	if err != nil {
		return "", false, fmt.Errorf("encode upgraded ask card: %w", err)
	}
	return string(out), true, nil
}

// UpgradeAskCardResponsePayload converts an old single-answer response
// ({cardId, type, additionalText, choice, file}) into {cardId, answers:[...]}
// with questionId = cardId (matching UpgradeAskCardPayload). A payload that
// already has "answers" is returned unchanged.
func UpgradeAskCardResponsePayload(raw string) (string, bool, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "", false, fmt.Errorf("ask card response payload: %w", err)
	}
	if _, ok := m["answers"]; ok {
		return raw, false, nil
	}
	if _, ok := m["type"]; !ok {
		return raw, false, nil
	}
	a := map[string]json.RawMessage{}
	if id, ok := m["cardId"]; ok {
		a["questionId"] = id
	}
	for _, k := range []string{"type", "additionalText", "choice", "file"} {
		if v, ok := m[k]; ok {
			a[k] = v
		}
	}
	ab, err := json.Marshal(a)
	if err != nil {
		return "", false, fmt.Errorf("encode upgraded answer: %w", err)
	}
	out, err := json.Marshal(map[string]json.RawMessage{
		"cardId":  m["cardId"],
		"answers": json.RawMessage("[" + string(ab) + "]"),
	})
	if err != nil {
		return "", false, fmt.Errorf("encode upgraded response: %w", err)
	}
	return string(out), true, nil
}
