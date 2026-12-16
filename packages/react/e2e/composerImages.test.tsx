/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

/**
 * Unit-speed (no llmd binary). Image attachments: composer paste/drop/pick,
 * removable thumbnails, inline rejection of bad type or size, `onSend` getting
 * the images, and a sent image surviving the history round trip and rendering
 * on the user's message.
 */

import React from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { act } from 'react-dom/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MantineProvider } from '@mantine/core';
import { UserMessage, libraryMessageToProto, protoMessageToLibraryMessage } from '@pyxis-llm/client';
import { ChatMessage, Composer } from '@pyxis-llm/react';

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => {
    root.unmount();
  });
  container.remove();
});

function render(node: React.ReactElement) {
  act(() => {
    root.render(<MantineProvider>{node}</MantineProvider>);
  });
}

async function settle() {
  for (let i = 0; i < 5; i++) {
    // eslint-disable-next-line no-await-in-loop
    await act(async () => {
      await new Promise((r) => setTimeout(r, 5));
    });
  }
}

function png(name = 'a.png', size = 4): File {
  return new File([new Uint8Array(size).fill(1)], name, { type: 'image/png' });
}

function pick(files: File[]) {
  const input = container.querySelector('[data-llmd-composer-image-input]') as HTMLInputElement;
  Object.defineProperty(input, 'files', { value: files, configurable: true });
  act(() => {
    input.dispatchEvent(new Event('change', { bubbles: true }));
  });
}

function thumbs() {
  return container.querySelectorAll('.llmd-composer__image img');
}

function alertText() {
  return container.querySelector('[role="alert"]')?.textContent ?? '';
}

describe('Composer images', () => {
  it('shows a thumbnail for a picked image, removes it, and sends it', async () => {
    const onSend = vi.fn();
    render(<Composer allowImages onSend={onSend} />);
    pick([png()]);
    await settle();
    expect(thumbs().length).toBe(1);

    const remove = container.querySelector('button[aria-label="Remove a.png"]') as HTMLButtonElement;
    act(() => remove.click());
    expect(thumbs().length).toBe(0);

    pick([png('b.png')]);
    await settle();
    const send = container.querySelector('button.llmd-composer__send') as HTMLButtonElement;
    act(() => send.click());
    expect(onSend).toHaveBeenCalledTimes(1);
    const images = onSend.mock.calls[0][2];
    expect(images).toHaveLength(1);
    expect(images[0].mimeType).toBe('image/png');
    expect(images[0].src.startsWith('data:image/png;base64,')).toBe(true);
    expect(thumbs().length).toBe(0);
  });

  it('accepts a pasted image', async () => {
    render(<Composer allowImages onSend={() => {}} />);
    const ta = container.querySelector('textarea') as HTMLTextAreaElement;
    const ev = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(ev, 'clipboardData', { value: { files: [png('p.png')] } });
    act(() => {
      ta.dispatchEvent(ev);
    });
    await settle();
    expect(thumbs().length).toBe(1);
  });

  it('accepts a dropped image', async () => {
    render(<Composer allowImages onSend={() => {}} />);
    const el = container.querySelector('.llmd-composer') as HTMLElement;
    const ev = new Event('drop', { bubbles: true, cancelable: true });
    Object.defineProperty(ev, 'dataTransfer', { value: { files: [png('d.png')] } });
    act(() => {
      el.dispatchEvent(ev);
    });
    await settle();
    expect(thumbs().length).toBe(1);
  });

  it('rejects a non-image file inline', async () => {
    render(<Composer allowImages onSend={() => {}} />);
    pick([new File(['x'], 'notes.txt', { type: 'text/plain' })]);
    await settle();
    expect(thumbs().length).toBe(0);
    expect(alertText()).toBe('notes.txt: use PNG, JPEG, GIF or WebP');
  });

  it('rejects an image over 5 MB inline', async () => {
    render(<Composer allowImages onSend={() => {}} />);
    pick([png('big.png', 5 * 1024 * 1024 + 1)]);
    await settle();
    expect(thumbs().length).toBe(0);
    expect(alertText()).toBe('big.png: larger than 5 MB');
  });

  it('offers no image input unless allowImages is set', () => {
    render(<Composer onSend={() => {}} />);
    expect(container.querySelector('[data-llmd-composer-image-input]')).toBeNull();
  });
});

describe('Sent images after reload', () => {
  const bytes = new Uint8Array([137, 80, 78, 71]);

  it('round-trips a user message with images through the converters', () => {
    const m = Object.assign(new UserMessage('look', 'u1'), {
      images: [{ mimeType: 'image/png', data: bytes }],
    });
    const back = protoMessageToLibraryMessage(libraryMessageToProto(m));
    const images = (back.metadata as { images: Array<{ mimeType: string; src: string }> }).images;
    expect(images).toHaveLength(1);
    expect(images[0].mimeType).toBe('image/png');
    expect(images[0].src).toBe('data:image/png;base64,iVBORw==');
  });

  it('ChatMessage renders the images on a user message', () => {
    render(
      <ChatMessage
        message={{
          id: 'u1',
          role: 'user',
          content: 'look',
          metadata: { images: [{ mimeType: 'image/png', src: 'data:image/png;base64,iVBORw==' }] },
        }}
      />
    );
    const img = container.querySelector('.chat-message__images img') as HTMLImageElement;
    expect(img).not.toBeNull();
    expect(img.getAttribute('src')).toBe('data:image/png;base64,iVBORw==');
  });
});
