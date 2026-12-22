import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import NodesPage from '@/pages/nodes/NodesPage';
import { HttpUtil, Msg } from '@/utils';
import type { NodeRecord } from '@/schemas/node';
import { renderWithProviders } from './test-utils';

const state = vi.hoisted(() => ({ nodes: [] as NodeRecord[], refetch: vi.fn() }));

vi.mock('@/api/queries/useNodesQuery', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/queries/useNodesQuery')>()),
  useNodeOverviewQuery: () => ({
    nodes: state.nodes,
    loading: false,
    fetched: true,
    fetchError: '',
    refetch: state.refetch,
  }),
}));
vi.mock('@/pages/nodes/NodeFormModal', () => ({ default: () => null }));
vi.mock('@/layouts/AppSidebar', () => ({ default: () => null }));

beforeEach(() => {
  state.nodes = [
    { id: 7, name: 'edge-seven', kind: 'agent', guid: 'seven', enable: true, status: 'online' },
  ];
});
afterEach(() => vi.restoreAllMocks());

describe('the closed ports of an agent node', () => {
  it('opens from the row of the node and asks that node', async () => {
    const get = vi.spyOn(HttpUtil, 'get').mockImplementation(async (url: string) =>
      url === '/panel/api/nodes/portguard/7'
        ? new Msg(true, '', {
            available: true,
            candidates: [
              {
                port: 8443,
                proto: 'tcp',
                label: 'xhttp (vless)',
                viaFrontProxy: false,
                loopback: false,
                closed: false,
                protected: false,
              },
            ],
          })
        : new Msg(true, '', {}),
    );
    renderWithProviders(<NodesPage />);

    fireEvent.click(screen.getByRole('button', { name: 'Closed ports' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('Closed ports of edge-seven')).toBeTruthy();
    await waitFor(() => expect(within(dialog).getByText('8443/tcp')).toBeTruthy());
    expect(get.mock.calls.map((c) => c[0])).not.toContain('/panel/api/xray/portguard');
  });
});
