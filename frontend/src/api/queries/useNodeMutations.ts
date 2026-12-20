import { useMutation, useQueryClient } from '@tanstack/react-query';

import { HttpUtil, Msg } from '@/utils';
import { parseMsg } from '@/utils/zodValidate';
import { keys } from '@/api/queryKeys';
import type { NodeRecord } from '@/api/queries/useNodesQuery';
import {
  AgentPairingSchema,
  ProbeResultSchema,
  type AgentFormValues,
  type AgentPairing,
  type ProbeResult,
} from '@/schemas/node';

export type { AgentPairing, ProbeResult };

export type AgentNodePayload = Pick<
  AgentFormValues,
  | 'name'
  | 'remark'
  | 'address'
  | 'port'
  | 'pull'
  | 'masterUrl'
  | 'masterPin'
  | 'allowPrivateAddress'
  | 'outboundTag'
  | 'tags'
  | 'sidecars'
  | 'decoyMode'
  | 'decoyTemplate'
  | 'decoyProxyUrl'
  | 'decoySite'
  | 'decoyDomain'
  | 'decoyCert'
  | 'decoyEmail'
  | 'decoyCertFile'
  | 'decoyKeyFile'
  | 'decoyPort'
>;

// How an agent node is paired again: a node that the panel dials the way it was when nothing is said, and one that dials the panel with its address.
export interface AgentRepairPayload {
  pull?: boolean;
  port?: number;
  masterUrl?: string;
  masterPin?: string;
}

export interface NodeUpdateResult {
  id: number;
  name?: string;
  ok: boolean;
  error?: string;
}

export interface RemoteInboundOption {
  tag: string;
  remark?: string;
  protocol?: string;
  port?: number;
}

export function useNodeMutations() {
  const queryClient = useQueryClient();
  const invalidate = () => {
    queryClient.invalidateQueries({ queryKey: keys.nodes.root() });
    queryClient.invalidateQueries({ queryKey: keys.inbounds.options() });
  };

  const createMut = useMutation({
    mutationFn: (payload: Partial<NodeRecord>) => HttpUtil.post('/panel/api/nodes/add', payload),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const createAgentMut = useMutation({
    mutationFn: async (payload: AgentNodePayload): Promise<Msg<AgentPairing>> => {
      const raw = await HttpUtil.post('/panel/api/nodes/addAgent', payload);
      return parseMsg(raw, AgentPairingSchema, 'nodes/addAgent');
    },
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const repairAgentMut = useMutation({
    mutationFn: async ({
      id,
      payload,
    }: {
      id: number;
      payload?: AgentRepairPayload;
    }): Promise<Msg<AgentPairing>> => {
      const raw = await HttpUtil.post(`/panel/api/nodes/repairAgent/${id}`, payload);
      return parseMsg(raw, AgentPairingSchema, 'nodes/repairAgent');
    },
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const updateMut = useMutation({
    mutationFn: ({ id, payload }: { id: number; payload: Partial<NodeRecord> }) =>
      HttpUtil.post(`/panel/api/nodes/update/${id}`, payload),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const restartXrayMut = useMutation({
    mutationFn: (id: number) =>
      HttpUtil.post(`/panel/api/nodes/restartXray/${id}`, undefined, { silentSuccess: true }),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  // The agent restarts AdGuard Home to take the new account, which the call waits for.
  const adguardLoginMut = useMutation({
    mutationFn: ({ id, user, password }: { id: number; user: string; password: string }) =>
      HttpUtil.post(
        `/panel/api/nodes/adguardLogin/${id}`,
        { user, password },
        {
          silentSuccess: true,
          timeout: 30000,
          headers: { 'Content-Type': 'application/json' },
        },
      ),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const removeMut = useMutation({
    mutationFn: (id: number) => HttpUtil.post(`/panel/api/nodes/del/${id}`),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const setEnableMut = useMutation({
    mutationFn: ({ id, enable }: { id: number; enable: boolean }) =>
      HttpUtil.post(`/panel/api/nodes/setEnable/${id}`, { enable }),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const probeMut = useMutation({
    mutationFn: async (id: number): Promise<Msg<ProbeResult>> => {
      const raw = await HttpUtil.post(`/panel/api/nodes/probe/${id}`);
      return parseMsg(raw, ProbeResultSchema, 'nodes/probe');
    },
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const updatePanelsMut = useMutation({
    mutationFn: ({ ids, dev }: { ids: number[]; dev: boolean }) =>
      HttpUtil.post<NodeUpdateResult[]>(
        '/panel/api/nodes/updatePanel',
        { ids, dev },
        {
          headers: { 'Content-Type': 'application/json' },
        },
      ),
    onSuccess: (msg) => {
      if (msg?.success) invalidate();
    },
  });

  const restartMut = useMutation({
    mutationFn: ({ id, target }: { id: number; target: 'xray' | 'panel' }) =>
      HttpUtil.post(
        `/panel/api/nodes/${target === 'xray' ? 'restartXray' : 'restartPanel'}/${id}`,
        undefined,
        {
          silent: true,
          timeout: 12000,
        },
      ),
    retry: false,
    onSuccess: (msg) => {
      if (msg?.success) queryClient.invalidateQueries({ queryKey: keys.nodes.root() });
    },
  });

  return {
    create: (payload: Partial<NodeRecord>) => createMut.mutateAsync(payload),
    createAgent: (payload: AgentNodePayload) => createAgentMut.mutateAsync(payload),
    repairAgent: (id: number, payload?: AgentRepairPayload) =>
      repairAgentMut.mutateAsync({ id, payload }),
    update: (id: number, payload: Partial<NodeRecord>) => updateMut.mutateAsync({ id, payload }),
    remove: (id: number) => removeMut.mutateAsync(id),
    restartXray: (id: number) => restartXrayMut.mutateAsync(id),
    adguardLogin: (id: number, user: string, password: string) =>
      adguardLoginMut.mutateAsync({ id, user, password }),
    setEnable: (id: number, enable: boolean) => setEnableMut.mutateAsync({ id, enable }),
    probe: (id: number) => probeMut.mutateAsync(id),
    restart: (id: number, target: 'xray' | 'panel') => restartMut.mutateAsync({ id, target }),
    updatePanels: (ids: number[], dev: boolean): Promise<Msg<NodeUpdateResult[]>> =>
      updatePanelsMut.mutateAsync({ ids, dev }),
    testConnection: async (payload: Partial<NodeRecord>): Promise<Msg<ProbeResult>> => {
      const raw = await HttpUtil.post('/panel/api/nodes/test', payload);
      return parseMsg(raw, ProbeResultSchema, 'nodes/test');
    },
    fetchFingerprint: (payload: Partial<NodeRecord>): Promise<Msg<string>> =>
      HttpUtil.post<string>('/panel/api/nodes/certFingerprint', payload),
    fetchInbounds: (payload: Partial<NodeRecord>): Promise<Msg<RemoteInboundOption[]>> =>
      HttpUtil.post<RemoteInboundOption[]>('/panel/api/nodes/inbounds', payload),
  };
}
