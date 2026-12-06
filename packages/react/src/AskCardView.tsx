/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

/**
 * Built-in renderer for llmd's first-class AskCard/AskCardResponse
 * conversational primitive. Unlike host-defined attachment kinds (which
 * always go through `renderAttachmentCard`), ask cards are rendered by
 * @pyxis-llm/react automatically — the whole point of making them first-class
 * llmd vocabulary is that a host never has to re-implement this UI.
 *
 * A card holds one or more questions (one per ask_user call of a round).
 *
 * Two render modes, chosen purely by whether a response is present:
 *   - Unanswered: an interactive form per question (choice/text/file) with two
 *     submit buttons: "Answer & continue" (primary; the agent's next turn may
 *     run tools) and "Answer & stop" (the agent replies without running tools).
 *   - Answered: a read-only summary of what was submitted.
 *
 * `onSubmit` is host-supplied because ANSWERING requires persisting the
 * response (an UpsertSessionAttachment call) — this component only builds
 * the typed AskCardResponse and hands it off; it never talks to llmd itself.
 */

import { Component, useState, type ErrorInfo, type ReactNode } from 'react';
import {
  Button,
  Checkbox,
  CloseButton,
  FileInput,
  Group,
  NativeSelect,
  Radio,
  Stack,
  Text,
  Textarea,
} from '@mantine/core';
import type {
  AskCard,
  AskCardResponse,
  AskChoiceOption,
  AskQuestion,
  AskQuestionResponse,
} from '@pyxis-llm/core';

/**
 * The explanation under one choice: its one-line description, then (for the
 * recommended option) the reason it is recommended, so neither has to be dug
 * out of the card's text. Spans, not divs: Mantine renders `description`
 * inside a <p>.
 */
function optionExplanation(cardId: string, option: AskChoiceOption | undefined): ReactNode {
  if (!option || (!option.description && !option.recommendation)) return undefined;
  return (
    <>
      {option.description && (
        <span style={{ display: 'block' }} data-testid={`ask-card-${cardId}-desc-${option.label}`}>
          {option.description}
        </span>
      )}
      {option.recommendation && (
        <Text
          component="span"
          size="xs"
          fw={500}
          c="teal"
          style={{ display: 'block' }}
          data-testid={`ask-card-${cardId}-rec-${option.label}`}
        >
          ★ Recommended: {option.recommendation}
        </Text>
      )}
    </>
  );
}

/**
 * How the agent should proceed after an ask-card answer. Passed alongside the
 * response by `AskCardView` and threaded to llmd's AnswerAskCard.
 */
export type AskCardSubmitOptions = {
  /**
   * ANSWER: normal turn. ANSWER_LIMITED ("Answer and do just this"): at most
   * `maxToolRounds` rounds of tool calls, then a text-only reply. SAVE: no
   * turn; the answer is attached to the user's next message.
   */
  mode: 'ANSWER' | 'ANSWER_LIMITED' | 'SAVE';
  /** Only set with ANSWER_LIMITED (selector value, default 1). */
  maxToolRounds?: number;
};

export type AskCardViewProps = {
  card: AskCard;
  /** The persisted response, if this card has already been answered. */
  response?: AskCardResponse | null;
  /** Called with the built response when the user submits. Omit to render read-only. */
  onSubmit?: (response: AskCardResponse, options: AskCardSubmitOptions) => void;
  /**
   * Dismisses the card as though it was never asked (shown as an ✕ on an
   * unanswered card). Omit to hide the ✕.
   */
  onDismiss?: () => void;
  disabled?: boolean;
};

/** The ✕ that dismisses an ask card. Shared by the card and its fallbacks. */
export function AskCardDismissButton({ cardId, onDismiss }: { cardId: string; onDismiss: () => void }) {
  return (
    <CloseButton
      size="sm"
      onClick={onDismiss}
      title="Dismiss this question"
      aria-label="Dismiss this question"
      data-testid={`ask-card-${cardId}-dismiss`}
    />
  );
}

/**
 * A muted one-liner for a card that cannot be shown (undecodable payload, or
 * it crashed while rendering), with the ✕ when dismissing is wired, so a
 * broken card can still be cleared away.
 */
export function AskCardUnavailable({
  cardId,
  label,
  onDismiss,
}: {
  cardId: string;
  label: string;
  onDismiss?: () => void;
}) {
  return (
    <Group gap={4} wrap="nowrap" data-testid={`ask-card-${cardId}-unavailable`}>
      <span title={`Ask card: ${cardId}`} style={{ opacity: 0.6, fontStyle: 'italic' }}>
        {label}
      </span>
      {onDismiss && <AskCardDismissButton cardId={cardId} onDismiss={onDismiss} />}
    </Group>
  );
}

type AskCardErrorBoundaryProps = { cardId: string; onDismiss?: () => void; children: ReactNode };

/**
 * Keeps one broken card from taking down the whole transcript: if the card
 * throws while rendering, it is replaced by a dismissable "failed to render"
 * line and the rest of the chat carries on.
 */
export class AskCardErrorBoundary extends Component<AskCardErrorBoundaryProps, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    // eslint-disable-next-line no-console
    console.error(`AskCardView: card ${this.props.cardId} failed to render`, error, info.componentStack);
  }

  render(): ReactNode {
    if (this.state.failed) {
      return (
        <AskCardUnavailable
          cardId={this.props.cardId}
          label="[this question failed to render]"
          onDismiss={this.props.onDismiss}
        />
      );
    }
    return this.props.children;
  }
}

async function fileToBase64(file: File): Promise<string> {
  const buf = await file.arrayBuffer();
  const bytes = new Uint8Array(buf);
  let binary = '';
  for (let i = 0; i < bytes.byteLength; i++) binary += String.fromCharCode(bytes[i]!);
  return btoa(binary);
}

/** The user's in-progress input for one question. */
type Draft = { selected: string[]; text: string; additional: string; file: File | null };

const EMPTY_DRAFT: Draft = { selected: [], text: '', additional: '', file: null };

function isAnswerable(question: AskQuestion, d: Draft): boolean {
  if (question.type === 'choice') return d.selected.length > 0;
  if (question.type === 'file') return d.file != null;
  return d.text.trim().length > 0;
}

/** One-line, human-readable summary of an answer ("Selected: A", "Uploaded: f.pdf", or the text). */
export function answerSummary(response: AskQuestionResponse): string {
  if (response.type === 'choice' && response.choice) {
    return response.choice.selected.length > 0
      ? `Selected: ${response.choice.selected.join(', ')}`
      : 'No option selected';
  }
  if (response.type === 'file' && response.file) {
    return `Uploaded: ${response.file.fileName}`;
  }
  return response.additionalText?.trim() || '(no answer)';
}

async function buildAnswer(question: AskQuestion, d: Draft): Promise<AskQuestionResponse | null> {
  const note =
    question.allowAdditionalText && d.additional.trim() ? { additionalText: d.additional.trim() } : {};
  if (question.type === 'choice') {
    return { questionId: question.id, type: 'choice', choice: { selected: d.selected }, ...note };
  }
  if (question.type === 'file') {
    if (!d.file) return null;
    return {
      questionId: question.id,
      type: 'file',
      file: {
        fileName: d.file.name,
        mimeType: d.file.type,
        sizeBytes: d.file.size,
        contentBase64: await fileToBase64(d.file),
      },
      ...note,
    };
  }
  return { questionId: question.id, type: 'text', additionalText: d.text.trim() };
}

function AskQuestionFields({
  cardId,
  question,
  draft,
  onChange,
  disabled,
}: {
  cardId: string;
  question: AskQuestion;
  draft: Draft;
  onChange: (d: Draft) => void;
  disabled: boolean;
}) {
  // Test ids keep the single-question form (`ask-card-<id>-…`) for the first
  // and only question; later questions are suffixed with their question id.
  const tid = cardId;
  const optionByLabel = new Map<string, AskChoiceOption>(
    (question.choice?.options ?? []).map((o) => [o.label, o])
  );
  return (
    <Stack gap={6}>
      <Text fw={600} size="sm">
        {question.title}
      </Text>
      {question.text && (
        <Text size="sm" c="dimmed">
          {question.text}
        </Text>
      )}

      {question.type === 'choice' &&
        question.choice &&
        (question.choice.allowMultiple ? (
          <Stack gap={6}>
            {question.choice.choices.map((choice) => (
              <Checkbox
                key={choice}
                label={choice}
                description={optionExplanation(tid, optionByLabel.get(choice))}
                checked={draft.selected.includes(choice)}
                disabled={disabled}
                onChange={(e) => {
                  const checked = e.currentTarget.checked;
                  onChange({
                    ...draft,
                    selected: checked
                      ? [...draft.selected, choice]
                      : draft.selected.filter((c) => c !== choice),
                  });
                }}
                data-testid={`ask-card-${tid}-choice-${choice}`}
              />
            ))}
          </Stack>
        ) : (
          <Radio.Group
            value={draft.selected[0] ?? ''}
            onChange={(v) => onChange({ ...draft, selected: [v] })}
          >
            <Stack gap={6}>
              {question.choice.choices.map((choice) => (
                <Radio
                  key={choice}
                  value={choice}
                  label={choice}
                  description={optionExplanation(tid, optionByLabel.get(choice))}
                  disabled={disabled}
                  data-testid={`ask-card-${tid}-choice-${choice}`}
                />
              ))}
            </Stack>
          </Radio.Group>
        ))}

      {question.type === 'text' && (
        <Textarea
          value={draft.text}
          onChange={(e) => onChange({ ...draft, text: e.currentTarget.value })}
          disabled={disabled}
          data-testid={`ask-card-${tid}-text`}
        />
      )}

      {question.type === 'file' && (
        <FileInput
          value={draft.file}
          onChange={(f) => onChange({ ...draft, file: f })}
          disabled={disabled}
          accept={question.file?.acceptedMimeTypes?.join(',') || undefined}
          data-testid={`ask-card-${tid}-file`}
        />
      )}

      {question.allowAdditionalText && question.type !== 'text' && (
        <Textarea
          placeholder="Additional notes (optional)"
          value={draft.additional}
          onChange={(e) => onChange({ ...draft, additional: e.currentTarget.value })}
          disabled={disabled}
          data-testid={`ask-card-${tid}-additional`}
        />
      )}
    </Stack>
  );
}

export function AskCardView({ card, response, onSubmit, onDismiss, disabled }: AskCardViewProps) {
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [submitting, setSubmitting] = useState(false);
  const [rounds, setRounds] = useState('1');

  const answered = response != null;
  const draftOf = (q: AskQuestion): Draft => drafts[q.id] ?? EMPTY_DRAFT;
  const allAnswerable = card.questions.every((q) => isAnswerable(q, draftOf(q)));

  async function handleSubmit(mode: AskCardSubmitOptions['mode']) {
    if (!onSubmit || submitting) return;
    setSubmitting(true);
    try {
      const answers: AskQuestionResponse[] = [];
      for (const q of card.questions) {
        const a = await buildAnswer(q, draftOf(q));
        if (!a) return;
        answers.push(a);
      }
      onSubmit({ cardId: card.id, answers }, mode === 'ANSWER_LIMITED' ? { mode, maxToolRounds: Number(rounds) || 1 } : { mode });
    } finally {
      setSubmitting(false);
    }
  }

  if (answered) {
    return (
      <Stack gap={4} className="ask-card ask-card--answered" data-testid={`ask-card-${card.id}`}>
        {card.questions.map((q) => {
          const a = response!.answers.find((x) => x.questionId === q.id);
          return (
            <Stack key={q.id} gap={2}>
              <Text fw={600} size="sm">
                {q.title}
              </Text>
              {q.text && (
                <Text size="sm" c="dimmed">
                  {q.text}
                </Text>
              )}
              {a && (
                <Text size="sm" fw={500} data-testid={`ask-card-answer-${card.id}`}>
                  {answerSummary(a)}
                </Text>
              )}
              {a && a.type !== 'text' && a.additionalText?.trim() && (
                <Text size="sm" c="dimmed">
                  {a.additionalText}
                </Text>
              )}
            </Stack>
          );
        })}
      </Stack>
    );
  }

  return (
    <Stack gap={6} className="ask-card" data-testid={`ask-card-${card.id}`}>
      {onDismiss && (
        <Group justify="flex-end">
          <AskCardDismissButton cardId={card.id} onDismiss={onDismiss} />
        </Group>
      )}
      {card.questions.map((q) => (
        <AskQuestionFields
          key={q.id}
          cardId={card.id}
          question={q}
          draft={draftOf(q)}
          onChange={(d) => setDrafts((prev) => ({ ...prev, [q.id]: d }))}
          disabled={!!disabled || submitting}
        />
      ))}

      <Group justify="flex-end" gap="xs">
        <Button
          size="xs"
          variant="subtle"
          onClick={() => void handleSubmit('SAVE')}
          disabled={disabled || submitting || !allAnswerable}
          title="Save the answer; it is attached to your next message and no turn starts"
          data-testid={`ask-card-${card.id}-save`}
        >
          Save answer
        </Button>
        <Button
          size="xs"
          variant="light"
          color="orange"
          onClick={() => void handleSubmit('ANSWER_LIMITED')}
          disabled={disabled || submitting || !allAnswerable}
          title="Send the answer; the agent runs only the chosen number of tool rounds, then replies"
          data-testid={`ask-card-${card.id}-submit-limited`}
        >
          Answer and do just this
        </Button>
        <NativeSelect
          size="xs"
          w={60}
          aria-label="Tool rounds"
          value={rounds}
          onChange={(e) => setRounds(e.currentTarget.value)}
          data={['1', '2', '3', '4', '5']}
          disabled={disabled || submitting}
          data-testid={`ask-card-${card.id}-rounds`}
        />
        <Button
          size="xs"
          onClick={() => void handleSubmit('ANSWER')}
          disabled={disabled || submitting || !allAnswerable}
          title="Send the answer and let the agent take a normal turn"
          data-testid={`ask-card-${card.id}-submit`}
        >
          Answer
        </Button>
      </Group>
    </Stack>
  );
}
