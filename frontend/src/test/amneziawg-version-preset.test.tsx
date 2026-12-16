import { Form } from 'antd';
import { FormProvider, useForm, type UseFormReturn } from 'react-hook-form';
import { describe, expect, it, vi } from 'vitest';
import { act, fireEvent, screen, within } from '@testing-library/react';

import {
  type AwgClientVersion,
  type AwgObfuscation,
  generateAwgObfuscation,
} from '@/lib/xray/amneziawg-obfuscation';
import type { CpsSlot, I1ProfileChoice } from '@/lib/xray/i1Generators';
import AmneziawgFields from '@/pages/inbounds/form/protocols/amneziawg';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

interface FormValues {
  nodeId: number | null;
  settings: { server: AwgObfuscation & { kernelMode: boolean; awgVersion: string } };
}

// The fork's form carries more props than the picker needs; none of them is exercised here.
const noop = () => {};
const CPS_PROFILES: Record<CpsSlot, I1ProfileChoice> = {
  i1: 'random',
  i2: 'random',
  i3: 'random',
  i4: 'random',
  i5: 'random',
};

function renderFields(server: AwgObfuscation, { editing = false, awgVersion = '2' } = {}) {
  vi.spyOn(HttpUtil, 'get').mockResolvedValue(new Msg(true, '', { ready: true, blockers: [] }));
  const form: { current?: UseFormReturn<FormValues> } = {};
  function Harness() {
    const methods = useForm<FormValues>({
      defaultValues: {
        nodeId: null,
        settings: { server: { ...server, kernelMode: false, awgVersion } },
      },
    });
    form.current = methods;
    return (
      <FormProvider {...methods}>
        <Form>
          <AmneziawgFields
            awgPubKey="public-key"
            inboundId={null}
            regenInboundAwg={noop}
            regenInboundAwgHeaderProtectionKey={noop}
            regenInboundAwgContentPaddingAddition={noop}
            onAwgVersionChange={noop}
            regenInboundAwgRekeyAfterTime={noop}
            regenInboundAwgRekeyTimeout={noop}
            regenInboundAwgRejectAfterTime={noop}
            regenInboundAwgKeepaliveTimeout={noop}
            regenInboundAwgMaxHandshakeAttempts={noop}
            editing={editing}
            cpsProfiles={CPS_PROFILES}
            onCpsProfileChange={noop}
            onRegenCps={noop}
            quicCapturing={false}
            onQuicCapture={noop}
            onQuicCaptureAll={noop}
          />
        </Form>
      </FormProvider>
    );
  }
  renderWithProviders(<Harness />);
  return () => form.current!.getValues('settings.server');
}

const versionRadio = (version: AwgClientVersion) => screen.getByRole('radio', { name: version });

const regenerateButton = (version: AwgClientVersion) =>
  within(versionRadio(version).closest('.ant-form-item') as HTMLElement).getByRole('button', {
    name: 'Regenerate',
  });

// The latest dialog: a closed one stays in the DOM while it animates out.
async function confirmDialog() {
  const titles = await screen.findAllByText('Generate new obfuscation parameters?', {
    selector: '.ant-modal-confirm-title',
  });
  return titles[titles.length - 1].closest('.ant-modal-confirm') as HTMLElement;
}

describe('AmneziaWG client version presets in the inbound form', () => {
  it('opens a saved inbound on the version its values need', () => {
    renderFields(generateAwgObfuscation('2.0'), { editing: true });

    expect((versionRadio('2.0') as HTMLInputElement).checked).toBe(true);
    expect((versionRadio('3.1') as HTMLInputElement).checked).toBe(false);
  });

  it('rewrites the parameters of a new inbound for the version picked, without asking', () => {
    const server = renderFields(generateAwgObfuscation('3.1'));

    fireEvent.click(versionRadio('1.0'));

    expect(document.querySelector('.ant-modal-confirm')).toBeNull();
    expect(server()).toMatchObject({
      s3: 0,
      s4: 0,
      i1: '',
      headerProtectionKey: '',
      contentPaddingAddition: '',
      randomTrailers: false,
      disableCookies: false,
    });
    expect(server().h1).toMatch(/^\d+$/);
    expect((versionRadio('1.0') as HTMLInputElement).checked).toBe(true);
  });

  it('regenerates within the version the inbound is on', () => {
    const saved = generateAwgObfuscation('2.0');
    const server = renderFields(saved);

    fireEvent.click(regenerateButton('2.0'));

    expect(server().h1).not.toBe(saved.h1);
    expect(server().h1).toMatch(/^\d+-\d+$/);
    expect(server().headerProtectionKey).toBe('');
    expect(server().randomTrailers).toBe(false);
  });

  it('leaves every field of a saved inbound alone when the version change is cancelled', async () => {
    const saved = generateAwgObfuscation('3.1');
    const server = renderFields(saved, { editing: true, awgVersion: '3' });

    fireEvent.click(versionRadio('1.0'));
    const dialog = await confirmDialog();
    expect(dialog.textContent).toContain(
      'After you save, every existing client has to import its configuration again to connect.',
    );
    await act(async () => {
      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    });

    expect(server()).toEqual({ ...saved, kernelMode: false, awgVersion: '3' });
    expect((versionRadio('3.1') as HTMLInputElement).checked).toBe(true);
  });

  it('switches a saved inbound to the version picked once confirmed', async () => {
    const server = renderFields(generateAwgObfuscation('3.1'), { editing: true, awgVersion: '3' });

    fireEvent.click(versionRadio('1.0'));
    await act(async () => {
      fireEvent.click(within(await confirmDialog()).getByRole('button', { name: 'Regenerate' }));
    });

    expect(server()).toMatchObject({ s3: 0, s4: 0, headerProtectionKey: '', awgVersion: '2' });
    expect((versionRadio('1.0') as HTMLInputElement).checked).toBe(true);
  });

  it('asks before regenerating a saved inbound', async () => {
    const saved = generateAwgObfuscation('2.0');
    const server = renderFields(saved, { editing: true });

    fireEvent.click(regenerateButton('2.0'));
    await act(async () => {
      fireEvent.click(within(await confirmDialog()).getByRole('button', { name: 'Cancel' }));
    });
    expect(server()).toEqual({ ...saved, kernelMode: false, awgVersion: '2' });

    fireEvent.click(regenerateButton('2.0'));
    await act(async () => {
      fireEvent.click(within(await confirmDialog()).getByRole('button', { name: 'Regenerate' }));
    });
    expect(server().h1).not.toBe(saved.h1);
    expect(server().h1).toMatch(/^\d+-\d+$/);
  });

  // The fork declares the protocol ceiling next to the lines: the save refuses 3.x lines under a
  // ceiling of 2, so the preset has to carry it along in both directions.
  it('declares the ceiling the picked set needs: 3 for 3.1, 2 for the older generations', () => {
    const server = renderFields(generateAwgObfuscation('2.0'));

    fireEvent.click(versionRadio('3.1'));
    expect(server().awgVersion).toBe('3');
    expect(server().headerProtectionKey).not.toBe('');

    fireEvent.click(versionRadio('2.0'));
    expect(server().awgVersion).toBe('2');
    expect(server().headerProtectionKey).toBe('');

    fireEvent.click(versionRadio('3.1'));
    fireEvent.click(versionRadio('1.0'));
    expect(server().awgVersion).toBe('2');
    expect(server()).toMatchObject({ s3: 0, s4: 0, contentPaddingAddition: '' });
  });
});
