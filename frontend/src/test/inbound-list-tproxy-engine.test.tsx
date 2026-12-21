import { fireEvent, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import InboundList from '@/pages/inbounds/list/InboundList';
import type { DBInboundRecord, InboundListProps } from '@/pages/inbounds/list/types';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

const ENGINES = '/panel/api/inbounds/tproxyEngines';

function row(patch: Partial<DBInboundRecord>): DBInboundRecord {
  return {
    id: 3,
    enable: true,
    remark: 'telegram',
    subSortIndex: 0,
    port: 8443,
    protocol: 'tproxy',
    up: 0,
    down: 0,
    total: 0,
    expiryTime: 0,
    _expiryTime: null,
    nodeId: null,
    settings: { clients: [] },
    streamSettings: {},
    ...patch,
  };
}

function renderList(dbInbounds: DBInboundRecord[], patch: Partial<InboundListProps> = {}) {
  const props: InboundListProps = {
    dbInbounds,
    clientCountsPending: false,
    clientCount: {},
    onlineClients: [],
    lastOnlineMap: {},
    inboundSpeed: {},
    expireDiff: 0,
    trafficDiff: 0,
    pageSize: 0,
    isMobile: false,
    subEnable: false,
    nodesById: new Map(),
    hasActiveNode: false,
    hosts: [],
    onAddInbound: () => {},
    onGeneralAction: () => {},
    onRowAction: () => {},
    onBulkDelete: async () => false,
    ...patch,
  };
  renderWithProviders(
    <MemoryRouter>
      <InboundList {...props} />
    </MemoryRouter>,
  );
}

// The server: the engines of the inbounds it names, and nothing for any other path.
function serve(engines: unknown[]) {
  return vi.spyOn(HttpUtil, 'get').mockImplementation(async (url: string) => {
    if (url === ENGINES) return new Msg(true, '', engines);
    return new Msg(true, '', {});
  });
}

const askedForEngines = (get: ReturnType<typeof serve>) =>
  get.mock.calls.some((call) => call[0] === ENGINES);

afterEach(() => {
  vi.restoreAllMocks();
});

describe('the inbounds list and the engine of a Telegram web proxy inbound', () => {
  it('tags an enabled local tproxy inbound with the state of its engine', async () => {
    serve([{ inboundId: 3, running: false, reason: 'noDomain' }]);
    renderList([row({})]);

    expect(await screen.findByText('Engine stopped')).toBeTruthy();
    expect(screen.queryByText('Engine running')).toBeNull();
  });

  it('says that an engine runs', async () => {
    serve([{ inboundId: 3, running: true }]);
    renderList([row({})]);

    expect(await screen.findByText('Engine running')).toBeTruthy();
  });

  it('looks again every ten seconds, as an engine starts within that time', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let answer: unknown[] = [{ inboundId: 3, running: false, reason: 'notStarted' }];
      vi.spyOn(HttpUtil, 'get').mockImplementation(async (url: string) =>
        url === ENGINES ? new Msg(true, '', answer) : new Msg(true, '', {}),
      );
      renderList([row({})]);
      await screen.findByText('Engine stopped');

      answer = [{ inboundId: 3, running: true }];
      await vi.advanceTimersByTimeAsync(10_000);

      expect(await screen.findByText('Engine running')).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it('tells the state of the engine in the info of the inbound on a phone', async () => {
    serve([{ inboundId: 3, running: false, reason: 'noClients' }]);
    renderList([row({})], { isMobile: true });

    fireEvent.click(await screen.findByRole('button', { name: 'Inbound Information' }));

    expect(await screen.findByText('Engine stopped')).toBeTruthy();
  });

  it('tags each inbound with the state of its own engine', async () => {
    serve([
      { inboundId: 3, running: true },
      { inboundId: 4, running: false, reason: 'failed', detail: 'boom' },
    ]);
    renderList([row({}), row({ id: 4, remark: 'second', port: 8444 })]);

    const [first, second] = await Promise.all([
      screen.findByText('Engine running'),
      screen.findByText('Engine stopped'),
    ]);
    const rowOf = (el: HTMLElement) => el.closest('tr')?.textContent ?? '';
    expect(rowOf(first)).toContain('telegram');
    expect(rowOf(second)).toContain('second');
  });

  it('tags an inbound on a node with what its agent last said', async () => {
    serve([{ inboundId: 3, running: false, reason: 'nodeUnreported' }]);
    renderList([row({ nodeId: 2 })]);

    expect(await screen.findByText('Engine stopped')).toBeTruthy();
  });

  it.each([
    ['there is no tproxy inbound', [row({ protocol: 'vless' })]],
    ['the tproxy inbound is off', [row({ enable: false })]],
  ])('does not ask for engines when %s', async (_why, rows) => {
    const get = serve([{ inboundId: 3, running: true }]);
    renderList(rows);

    await screen.findByText(rows[0].remark);
    expect(askedForEngines(get)).toBe(false);
    expect(screen.queryByText('Engine running')).toBeNull();
  });
});
