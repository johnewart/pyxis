/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

import React from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { act } from 'react-dom/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MantineProvider } from '@mantine/core';
import {
  ImageInputControl,
  ModelCapabilities,
  ProviderList,
  type ProviderListProps,
} from '@pyxis-llm/react';

type Model = React.ComponentProps<typeof ImageInputControl>['model'];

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

function render(node: React.ReactNode) {
  act(() => {
    root.render(<MantineProvider>{node}</MantineProvider>);
  });
}

function radio(value: string): HTMLInputElement {
  const input = container.querySelector<HTMLInputElement>(`input[type="radio"][value="${value}"]`);
  if (!input) throw new Error(`no "${value}" option`);
  return input;
}

function checked(): string | undefined {
  return container.querySelector<HTMLInputElement>('input[type="radio"]:checked')?.value;
}

async function pick(value: string) {
  await act(async () => {
    radio(value).click();
  });
}

const model = (over: Partial<Model> = {}): Model => ({
  providerId: 'p1',
  modelId: 'm1',
  displayName: 'Model One',
  imageInput: 'unknown',
  imageInputSource: 'provider',
  ...over,
});

describe('ImageInputControl', () => {
  it('selects Auto unless a person set the value', () => {
    render(<ImageInputControl model={model({ imageInput: 'no', imageInputSource: 'learned' })} onSetImageInput={vi.fn()} />);
    expect(checked()).toBe('auto');
    expect(container.textContent).toContain('Auto (no)');
  });

  it('selects the user override', () => {
    render(<ImageInputControl model={model({ imageInput: 'yes', imageInputSource: 'user' })} onSetImageInput={vi.fn()} />);
    expect(checked()).toBe('yes');
    expect(container.textContent).not.toContain('Auto (');
  });

  it('labels Auto plainly when the answer is unknown', () => {
    render(<ImageInputControl model={model()} onSetImageInput={vi.fn()} />);
    expect(container.textContent).toContain('Auto');
    expect(container.textContent).not.toContain('Auto (');
  });

  it('sets yes / no and clears with Auto', async () => {
    const onSet = vi.fn();
    render(<ImageInputControl model={model()} onSetImageInput={onSet} />);
    await pick('no');
    expect(onSet).toHaveBeenLastCalledWith('p1', 'm1', 'no');

    render(<ImageInputControl model={model({ imageInput: 'no', imageInputSource: 'user' })} onSetImageInput={onSet} />);
    await pick('auto');
    expect(onSet).toHaveBeenLastCalledWith('p1', 'm1', null);
  });

  it('does not call back when the current choice is picked again', async () => {
    const onSet = vi.fn();
    render(<ImageInputControl model={model({ imageInput: 'yes', imageInputSource: 'user' })} onSetImageInput={onSet} />);
    await pick('yes');
    expect(onSet).not.toHaveBeenCalled();
  });

  it('is disabled for a provider that cannot send images', () => {
    render(<ImageInputControl model={model({ imageInput: 'no', imageInputSource: 'provider' })} onSetImageInput={vi.fn()} />);
    expect(radio('yes').disabled).toBe(true);
  });

  it('shows the error when saving fails', async () => {
    const onSet = vi.fn(async () => {
      throw new Error('boom');
    });
    render(<ImageInputControl model={model()} onSetImageInput={onSet} />);
    await pick('yes');
    expect(container.textContent).toContain('boom');
    expect(radio('yes').disabled).toBe(false);
  });
});

describe('ModelCapabilities', () => {
  it('renders one row per model, by display name', () => {
    render(
      <ModelCapabilities
        models={[model(), model({ modelId: 'm2', displayName: undefined })]}
        onSetImageInput={vi.fn()}
      />
    );
    expect(container.querySelectorAll('[data-testid^="model-caps-"]').length).toBe(2);
    expect(container.textContent).toContain('Model One');
    expect(container.textContent).toContain('m2');
  });

  it('says so when there are no models', () => {
    render(<ModelCapabilities models={[]} onSetImageInput={vi.fn()} />);
    expect(container.textContent).toContain('No models in catalog.');
  });
});

describe('ProviderList with onSetImageInput', () => {
  const props = (over: Partial<ProviderListProps> = {}): ProviderListProps => ({
    providers: [
      { id: 'p1', type: 'openai', defaultModel: 'm1', catalogModelCount: 1, userRegistered: true, stateful: false },
    ],
    models: [model()],
    onRefresh: vi.fn(),
    onAdd: vi.fn(),
    onUpdate: vi.fn(),
    onRemove: vi.fn(),
    loadConfig: vi.fn(async () => ({ type: 'anthropic' as const, apiKey: 'k' })),
    ...over,
  });

  it('shows capability controls only when the callback is given', () => {
    render(<ProviderList {...props()} />);
    expect(container.querySelector('[data-testid="model-caps-p1-m1"]')).toBeNull();

    const onSet = vi.fn();
    render(<ProviderList {...props({ onSetImageInput: onSet })} />);
    expect(container.querySelector('[data-testid="model-caps-p1-m1"]')).not.toBeNull();
  });
});
