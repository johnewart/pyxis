/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

/**
 * The message-entry surface: textarea (Enter to send, ⌥/Ctrl/⌘+Enter for the
 * alternate send, Shift+Enter for a newline), a send button labelled with what
 * it will do (see `sendMode`) plus a stop button while streaming, and two
 * slots (`beforeInput`, `afterInput`) for host-specific rows — an
 * attachments strip, a model switcher, paste pills, whatever. This
 * component owns none of that; it only owns "type text, hit send".
 */

import { useCallback, useRef, useState, type ClipboardEvent, type DragEvent, type KeyboardEvent, type ReactNode } from 'react';
import { ActionIcon, Button, Textarea } from '@mantine/core';
import { IconPhoto, IconPlayerStop, IconSend, IconX } from '@tabler/icons-react';
import { isAlternateSend, type SendMode } from './sendMode.js';
import {
  COMPOSER_IMAGE_MAX_COUNT,
  COMPOSER_IMAGE_MIME_TYPES,
  readComposerImage,
  type ComposerImage,
} from './composerImages.js';
import type { OutgoingImage } from './useLlmdChatDriver.js';

export type ComposerProps = {
  /**
   * Called with the trimmed text on submit. Empty text never submits.
   * `alternate` is true when ⌥, Ctrl or ⌘ is held (Enter or the button) — the
   * "other" send (e.g. interrupt instead of queue).
   */
  onSend: (text: string, alternate: boolean, images?: OutgoingImage[]) => void;
  /**
   * Let the user paste, drop or pick images (PNG, JPEG, GIF, WebP, up to 5 MB
   * each). They show as removable thumbnails and go to `onSend` as its third
   * argument. Off by default.
   */
  allowImages?: boolean;
  /**
   * Live send mode (`useSendMode`): labels the send button with what it will do
   * (Send / Queue / Interrupt) and flips it while a modifier is held in the
   * input. Omitted = a plain "Send" button.
   */
  sendMode?: SendMode;
  /** True while an assistant reply is streaming — swaps the send button for a stop button. */
  streaming?: boolean;
  /** Called when the stop button is clicked while `streaming`. */
  onStop?: () => void;
  placeholder?: string;
  disabled?: boolean;
  autoFocus?: boolean;
  /** Controlled value; omit to let the composer manage its own text state. */
  value?: string;
  onValueChange?: (text: string) => void;
  /** Row rendered above the textarea (e.g. attachment pills, paste chips). */
  beforeInput?: ReactNode;
  /** Row rendered below the textarea, to the left of the send/stop button (e.g. model switcher). */
  afterInput?: ReactNode;
  minRows?: number;
  maxRows?: number;
  className?: string;
};

export function Composer({
  onSend,
  allowImages = false,
  sendMode,
  streaming = false,
  onStop,
  placeholder = 'Message…',
  disabled = false,
  autoFocus = false,
  value,
  onValueChange,
  beforeInput,
  afterInput,
  minRows = 1,
  maxRows = 10,
  className,
}: ComposerProps) {
  const [internalValue, setInternalValue] = useState('');
  const isControlled = value !== undefined;
  const text = isControlled ? value : internalValue;
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [images, setImages] = useState<ComposerImage[]>([]);
  const [imageError, setImageError] = useState<string | null>(null);

  const addFiles = useCallback(
    async (files: File[]) => {
      if (!allowImages || files.length === 0) return;
      const added: ComposerImage[] = [];
      let error: string | null = null;
      for (const file of files) {
        if (images.length + added.length >= COMPOSER_IMAGE_MAX_COUNT) {
          error = `At most ${COMPOSER_IMAGE_MAX_COUNT} images per message`;
          break;
        }
        const result = await readComposerImage(file);
        if ('error' in result) error = result.error;
        else added.push(result.image);
      }
      if (added.length > 0) setImages((prev) => [...prev, ...added]);
      setImageError(error);
    },
    [allowImages, images.length]
  );

  const imageFilesOf = (list: DataTransfer | null): File[] =>
    list ? Array.from(list.files) : [];

  const handlePaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    if (!allowImages) return;
    const files = imageFilesOf(e.clipboardData);
    if (files.length === 0) return;
    e.preventDefault();
    void addFiles(files);
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    if (!allowImages) return;
    const files = imageFilesOf(e.dataTransfer);
    if (files.length === 0) return;
    e.preventDefault();
    void addFiles(files);
  };

  const setText = useCallback(
    (next: string) => {
      if (!isControlled) setInternalValue(next);
      onValueChange?.(next);
    },
    [isControlled, onValueChange]
  );

  const submit = useCallback(
    (alternate = false) => {
      const trimmed = text.trim();
      if ((!trimmed && images.length === 0) || disabled) return;
      if (images.length > 0) {
        onSend(
          trimmed,
          alternate,
          images.map(({ mimeType, data, src }) => ({ mimeType, data, src }))
        );
        setImages([]);
        setImageError(null);
      } else {
        onSend(trimmed, alternate);
      }
      setText('');
    },
    [text, images, disabled, onSend, setText]
  );

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    sendMode?.keyHandlers.onKeyDown(e);
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      submit(isAlternateSend(e));
    }
  };
  const label = sendMode?.label ?? 'Send';
  const hasText = !!text.trim() || images.length > 0;

  return (
    <div
      className={['llmd-composer', className].filter(Boolean).join(' ')}
      onDragOver={allowImages ? (e) => e.preventDefault() : undefined}
      onDrop={handleDrop}
    >
      {beforeInput ? <div className="llmd-composer__before">{beforeInput}</div> : null}
      {images.length > 0 ? (
        <div className="llmd-composer__images" style={{ display: 'flex', flexWrap: 'wrap', gap: 6, marginBottom: 6 }}>
          {images.map((img) => (
            <div key={img.id} className="llmd-composer__image" style={{ position: 'relative' }}>
              <img
                src={img.src}
                alt={img.name}
                style={{ height: 48, width: 48, objectFit: 'cover', borderRadius: 4, display: 'block' }}
              />
              <ActionIcon
                type="button"
                size="xs"
                variant="filled"
                color="gray"
                radius="xl"
                aria-label={`Remove ${img.name}`}
                style={{ position: 'absolute', top: -6, right: -6 }}
                onClick={() => setImages((prev) => prev.filter((p) => p.id !== img.id))}
              >
                <IconX size={10} stroke={2} />
              </ActionIcon>
            </div>
          ))}
        </div>
      ) : null}
      {imageError ? (
        <div className="llmd-composer__image-error" role="alert" style={{ color: 'var(--mantine-color-red-7)', fontSize: '0.75rem', marginBottom: 4 }}>
          {imageError}
        </div>
      ) : null}
      <div className="llmd-composer__row" style={{ display: 'flex', alignItems: 'flex-end', gap: 8 }}>
        <Textarea
          ref={textareaRef}
          className="llmd-composer__input"
          // Stable hook for hosts (e.g. paste/mention capture). Lands on the
          // <textarea> itself; part of the public contract — do not rename.
          data-llmd-composer-input=""
          style={{ flex: 1 }}
          value={text}
          onChange={(e) => setText(e.currentTarget.value)}
          onKeyDown={handleKeyDown}
          onPaste={handlePaste}
          onKeyUp={sendMode?.keyHandlers.onKeyUp}
          onBlur={sendMode?.keyHandlers.onBlur}
          placeholder={placeholder}
          disabled={disabled}
          autoFocus={autoFocus}
          autosize
          minRows={minRows}
          maxRows={maxRows}
        />
        {allowImages ? (
          <>
            <input
              ref={fileInputRef}
              type="file"
              accept={COMPOSER_IMAGE_MIME_TYPES.join(',')}
              multiple
              hidden
              data-llmd-composer-image-input=""
              onChange={(e) => {
                const files = Array.from(e.currentTarget.files ?? []);
                e.currentTarget.value = '';
                void addFiles(files);
              }}
            />
            <ActionIcon
              type="button"
              variant="subtle"
              color="gray"
              size="lg"
              aria-label="Add image"
              disabled={disabled}
              onClick={() => fileInputRef.current?.click()}
            >
              <IconPhoto size={16} stroke={1.75} />
            </ActionIcon>
          </>
        ) : null}
        {streaming ? (
          <ActionIcon
            type="button"
            variant="filled"
            color="red"
            size="lg"
            aria-label="Stop"
            onClick={onStop}
          >
            <IconPlayerStop size={16} stroke={1.75} />
          </ActionIcon>
        ) : null}
        {/* While a turn runs the send button only appears once there is text
            (Stop is the main action then); it says whether this queues or
            interrupts. */}
        {!streaming || hasText ? (
          <Button
            type="button"
            variant="filled"
            size="sm"
            className="llmd-composer__send"
            aria-label={label}
            data-send-behavior={sendMode?.behavior}
            leftSection={<IconSend size={14} stroke={1.75} />}
            disabled={disabled || !hasText}
            onClick={(e) => submit(isAlternateSend(e))}
          >
            {label}
          </Button>
        ) : null}
      </div>
      {afterInput ? <div className="llmd-composer__after">{afterInput}</div> : null}
    </div>
  );
}
