/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 *
 * Per-model capability controls (image input today). One compact row per
 * model: name, then Auto / Yes / No. Auto clears the override and uses the
 * provider's default (or what llmd learned). Transport-agnostic: the host
 * wires onSetImageInput to @pyxis-llm/client's setModelImageInput and
 * refetches the catalog.
 */

import { useState } from 'react';
import { Group, SegmentedControl, Stack, Text, Tooltip } from '@mantine/core';
import { IconPhoto } from '@tabler/icons-react';
import type { CatalogModelSummaryLike } from './modelCatalogSource.js';

export type ImageInputSetting = 'yes' | 'no' | null;

export type ModelCapabilitiesProps = {
  models: CatalogModelSummaryLike[];
  /** Set (yes / no) or clear (null) a model's image input override. */
  onSetImageInput: (providerId: string, modelId: string, value: ImageInputSetting) => Promise<void> | void;
};

type Choice = 'auto' | 'yes' | 'no';

function autoLabel(m: CatalogModelSummaryLike): string {
  if (m.imageInputSource === 'user' || !m.imageInput || m.imageInput === 'unknown') return 'Auto';
  return `Auto (${m.imageInput})`;
}

function autoTooltip(m: CatalogModelSummaryLike): string {
  if (m.imageInputSource === 'learned') return 'Learned: this model refused an image';
  if (!m.imageInput || m.imageInput === 'unknown') return 'Try images and learn from a refusal';
  return "Use the provider's default";
}

/** A provider that cannot send images at all: Yes would be refused. */
function cannotSendImages(m: CatalogModelSummaryLike): boolean {
  return m.imageInput === 'no' && m.imageInputSource === 'provider';
}

export type ImageInputControlProps = {
  model: CatalogModelSummaryLike;
  onSetImageInput: ModelCapabilitiesProps['onSetImageInput'];
};

/** The Auto / Yes / No image input switch for one model, without its name. */
export function ImageInputControl({ model, onSetImageInput }: ImageInputControlProps) {
  const [pending, setPending] = useState<Choice | null>(null);
  const [error, setError] = useState<string | null>(null);
  const current: Choice =
    model.imageInputSource === 'user' && (model.imageInput === 'yes' || model.imageInput === 'no')
      ? model.imageInput
      : 'auto';
  const locked = cannotSendImages(model);

  const change = async (next: string) => {
    const choice = next as Choice;
    if (choice === current) return;
    setPending(choice);
    setError(null);
    try {
      await onSetImageInput(model.providerId, model.modelId, choice === 'auto' ? null : choice);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(null);
    }
  };

  return (
    <Stack gap={0} align="flex-end" data-testid={`image-input-${model.providerId}-${model.modelId}`}>
        <Group gap={6} wrap="nowrap">
          <Tooltip label={locked ? "This provider can't send images" : 'Image input'}>
            <IconPhoto size={16} aria-label="Image input" />
          </Tooltip>
          <Tooltip label={autoTooltip(model)} disabled={current !== 'auto'}>
            <SegmentedControl
              size="xs"
              value={pending ?? current}
              disabled={locked || pending !== null}
              onChange={(v) => void change(v)}
              data={[
                { value: 'auto', label: autoLabel(model) },
                { value: 'yes', label: 'Yes' },
                { value: 'no', label: 'No' },
              ]}
            />
          </Tooltip>
        </Group>
      {error ? (
        <Text size="xs" c="red">
          {error}
        </Text>
      ) : null}
    </Stack>
  );
}

/** One model: its name, then its capability controls. */
export function ModelCapabilityRow({ model, onSetImageInput }: ImageInputControlProps) {
  return (
    <Group
      justify="space-between"
      wrap="nowrap"
      gap="xs"
      align="flex-start"
      data-testid={`model-caps-${model.providerId}-${model.modelId}`}
    >
      <Text size="sm" truncate>
        {(model.displayName ?? '').trim() || model.modelId}
      </Text>
      <ImageInputControl model={model} onSetImageInput={onSetImageInput} />
    </Group>
  );
}

export function ModelCapabilities({ models, onSetImageInput }: ModelCapabilitiesProps) {
  if (models.length === 0) {
    return (
      <Text size="sm" c="dimmed">
        No models in catalog.
      </Text>
    );
  }
  return (
    <Stack gap={4}>
      {models.map((m) => (
        <ModelCapabilityRow key={`${m.providerId}/${m.modelId}`} model={m} onSetImageInput={onSetImageInput} />
      ))}
    </Stack>
  );
}
