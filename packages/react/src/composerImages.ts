/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

/**
 * Image attachments in the composer: which files are accepted, and how a file
 * becomes an {@link OutgoingImage}. A rejected file returns a short message
 * the composer shows inline.
 */

import type { OutgoingImage } from './useLlmdChatDriver.js';

/** Image types the model providers accept. */
export const COMPOSER_IMAGE_MIME_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'] as const;

/** Largest image accepted, in bytes (5 MiB). */
export const COMPOSER_IMAGE_MAX_BYTES = 5 * 1024 * 1024;

/** Most images on one message. */
export const COMPOSER_IMAGE_MAX_COUNT = 8;

export type ComposerImage = OutgoingImage & { id: string; name: string };

export type ComposerImageResult = { image: ComposerImage } | { error: string };

/** Why `file` cannot be attached, or undefined when it can. */
export function composerImageProblem(file: { name?: string; type: string; size: number }): string | undefined {
  const label = file.name || 'image';
  if (!(COMPOSER_IMAGE_MIME_TYPES as readonly string[]).includes(file.type)) {
    return `${label}: use PNG, JPEG, GIF or WebP`;
  }
  if (file.size > COMPOSER_IMAGE_MAX_BYTES) {
    return `${label}: larger than ${COMPOSER_IMAGE_MAX_BYTES / (1024 * 1024)} MB`;
  }
  return undefined;
}

function readBytes(file: Blob): Promise<Uint8Array> {
  if (typeof file.arrayBuffer === 'function') {
    return file.arrayBuffer().then((b) => new Uint8Array(b));
  }
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(reader.error ?? new Error('read failed'));
    reader.onload = () => resolve(new Uint8Array(reader.result as ArrayBuffer));
    reader.readAsArrayBuffer(file);
  });
}

function toBase64(bytes: Uint8Array): string {
  let bin = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

/** Validates and reads one file. */
export async function readComposerImage(file: File): Promise<ComposerImageResult> {
  const problem = composerImageProblem(file);
  if (problem) return { error: problem };
  try {
    const data = await readBytes(file);
    return {
      image: {
        id: `img-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`,
        name: file.name || 'image',
        mimeType: file.type,
        data,
        src: `data:${file.type};base64,${toBase64(data)}`,
      },
    };
  } catch {
    return { error: `${file.name || 'image'}: could not read the file` };
  }
}
