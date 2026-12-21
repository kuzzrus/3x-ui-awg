import { fireEvent, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { TproxyEngineTag } from '@/pages/inbounds/list/TproxyEngineTag';
import { renderWithProviders } from './test-utils';

const hover = async (label: string) => {
  const tag = screen.getByText(label).closest('.ant-tag');
  if (!tag) throw new Error(`no tag with the text ${label}`);
  fireEvent.mouseEnter(tag);
};

describe('TproxyEngineTag', () => {
  it('says that the engine runs', () => {
    renderWithProviders(<TproxyEngineTag engine={{ inboundId: 3, running: true }} />);
    expect(screen.getByText('Engine running')).toBeTruthy();
    expect(screen.queryByText('Engine stopped')).toBeNull();
  });

  it.each([
    ['noClients', undefined, 'no client'],
    ['noDomain', undefined, 'no domain'],
    ['notStarted', undefined, 'not been started yet'],
    ['noDecoy', undefined, 'no decoy with a domain'],
    ['nodeUnreported', undefined, 'has not reported this engine'],
    [
      'failed',
      "Telegram's data centers are unreachable",
      "Telegram's data centers are unreachable",
    ],
  ])('tells why a stopped engine is stopped: %s', async (reason, detail, said) => {
    renderWithProviders(
      <TproxyEngineTag engine={{ inboundId: 3, running: false, reason, detail }} />,
    );
    expect(screen.queryByText('Engine running')).toBeNull();

    await hover('Engine stopped');

    await waitFor(() =>
      expect(document.body.textContent?.toLowerCase()).toContain(said.toLowerCase()),
    );
  });

  it('shows the last failure of an engine that still runs', async () => {
    renderWithProviders(
      <TproxyEngineTag engine={{ inboundId: 3, running: true, detail: 'the port is taken' }} />,
    );

    await hover('Engine running');

    await waitFor(() => expect(document.body.textContent).toContain('the port is taken'));
  });
});
