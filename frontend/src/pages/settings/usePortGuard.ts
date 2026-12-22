import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { HttpUtil } from '@/utils';
import { getMessage } from '@/utils/messageBus';
import { keys } from '@/api/queryKeys';

export interface GuardPort {
  port: number;
  proto: 'tcp' | 'udp';
}

export interface GuardCandidate extends GuardPort {
  label: string;
  inboundId?: number;
  viaFrontProxy: boolean;
  loopback: boolean;
  closed: boolean;
  protected: boolean;
}

// What the rules of the host do with an incoming packet that no rule lets in; '' when they could not be read.
export type FirewallPolicy = 'allow' | 'deny' | '';

// The firewall of the host, apart from the table of the guard itself.
export interface HostFirewall {
  readable: boolean;
  managers: string[];
  incoming4: FirewallPolicy;
  incoming6: FirewallPolicy;
}

export interface GuardStatus {
  available: boolean;
  closed: GuardPort[];
  pending: { deadlineMs: number; remainingMs: number; previous: GuardPort[] } | null;
  protected: GuardPort[];
  candidates: GuardCandidate[];
  leaseSeconds: number;
  // True when ports are saved as closed but the table of the guard is not in the kernel, so that they are open.
  rulesMissing: boolean;
  firewall: HostFirewall;
}

export interface GuardPlan {
  closed: GuardPort[];
  close: GuardPort[];
  open: GuardPort[];
  refused: { port: GuardPort; reason: string }[];
  lease: boolean;
  windowSeconds: number;
  ruleset: string;
}

// One row of the table: a port some service listens on, or a port that is closed though nothing lists it any more.
export interface GuardRow extends GuardPort {
  key: string;
  label: string;
  viaFrontProxy: boolean;
  loopback: boolean;
  protected: boolean;
  closed: boolean;
}

// The ports of the panel's own host, or of an agent node, which answer alike.
const baseOf = (nodeId?: number) =>
  nodeId === undefined ? '/panel/api/xray/portguard' : `/panel/api/nodes/portguard/${nodeId}`;
const JSON_BODY = { headers: { 'Content-Type': 'application/json' } };
// While a change waits to be confirmed the server may roll it back, so the page looks again every few seconds.
const POLL_MS = 3000;

export const portKey = (p: GuardPort) => `${p.port}/${p.proto}`;

// Whatever answers is made a whole status: the page reads its lists without asking whether they are there.
function wholeStatus(obj: Partial<GuardStatus>): GuardStatus {
  return {
    available: !!obj.available,
    closed: obj.closed ?? [],
    pending: obj.pending ?? null,
    protected: obj.protected ?? [],
    candidates: obj.candidates ?? [],
    leaseSeconds: obj.leaseSeconds ?? 120,
    rulesMissing: !!obj.rulesMissing,
    firewall: {
      readable: !!obj.firewall?.readable,
      managers: obj.firewall?.managers ?? [],
      incoming4: obj.firewall?.incoming4 ?? '',
      incoming6: obj.firewall?.incoming6 ?? '',
    },
  };
}

async function fetchStatus(base: string): Promise<GuardStatus> {
  const msg = await HttpUtil.get<GuardStatus>(base, undefined, { silent: true });
  if (!msg?.success || !msg.obj) throw new Error(msg?.msg || 'Failed to fetch the closed ports');
  return wholeStatus(msg.obj);
}

// The rows to show: the ports of the services, and the closed ones that no service lists any more, so that they can be opened.
function rowsOf(status: GuardStatus): GuardRow[] {
  const out: GuardRow[] = status.candidates.map((c) => ({
    port: c.port,
    proto: c.proto,
    key: portKey(c),
    label: c.label,
    viaFrontProxy: c.viaFrontProxy,
    loopback: c.loopback,
    protected: c.protected,
    closed: c.closed,
  }));
  // The server refuses a protected port whether or not a service lists it, so a closed one that no service lists is protected too.
  const neverClosed = new Set(status.protected.map(portKey));
  for (const p of status.closed) {
    if (!out.some((r) => r.key === portKey(p))) {
      out.push({
        ...p,
        key: portKey(p),
        label: '',
        viaFrontProxy: false,
        loopback: false,
        protected: neverClosed.has(portKey(p)),
        closed: true,
      });
    }
  }
  return out.sort((a, b) => a.port - b.port || a.proto.localeCompare(b.proto));
}

export function usePortGuard(nodeId?: number) {
  const base = baseOf(nodeId);
  const queryKey = nodeId === undefined ? keys.xray.portGuard() : keys.nodes.portGuard(nodeId);
  const queryClient = useQueryClient();
  const query = useQuery({
    queryKey,
    queryFn: () => fetchStatus(base),
    refetchInterval: (q) => (q.state.data?.pending ? POLL_MS : false),
  });
  const status = query.data ?? null;

  const rows = useMemo(() => (status ? rowsOf(status) : []), [status]);
  const alwaysOpen = useMemo(
    () => new Set(rows.filter((r) => r.protected).map((r) => r.key)),
    [rows],
  );

  // The admin's edit of the selection, kept with the closed set it was made against: when the server's set moves (a rollback by
  // the timer, say) the edit is stale and the selection is the truth again.
  const closedKey = status ? status.closed.map(portKey).sort().join(',') : '';
  const [edit, setEdit] = useState<{ base: string; keys: Set<string> } | null>(null);
  // An always-open port is never in the selection, as the server refuses a request that carries one: when one is closed anyway
  // (sshd moved onto it, say) it is unticked, and the next Apply opens it.
  const selected = useMemo(() => {
    const chosen =
      edit && edit.base === closedKey ? edit.keys : new Set(status?.closed.map(portKey) ?? []);
    return new Set([...chosen].filter((key) => !alwaysOpen.has(key)));
  }, [edit, closedKey, status, alwaysOpen]);

  const desired = useMemo<GuardPort[]>(
    () => rows.filter((r) => selected.has(r.key)).map((r) => ({ port: r.port, proto: r.proto })),
    [rows, selected],
  );
  const dirty = status ? [...selected].sort().join(',') !== closedKey : false;

  const toggle = (key: string, on: boolean) => {
    const next = new Set(selected);
    if (on) next.add(key);
    else next.delete(key);
    setEdit({ base: closedKey, keys: next });
  };

  const [plan, setPlan] = useState<GuardPlan | null>(null);
  const previewMutation = useMutation({
    mutationFn: async () => {
      const msg = await HttpUtil.post<GuardPlan>(
        base + '/plan',
        { ports: desired },
        { ...JSON_BODY, silent: true },
      );
      if (!msg?.success || !msg.obj) throw new Error(msg?.msg || 'Failed to plan');
      return msg.obj;
    },
    onSuccess: setPlan,
    // The request is silent, so that a refused plan is not told twice; a failed one has to be told by this.
    onError: (error) => getMessage().error(error.message),
  });

  // The answer of an action is the new status, which takes the place of the one on the page.
  const action = useMutation({
    mutationFn: async ({ path, body }: { path: string; body?: unknown }) => {
      const msg = await HttpUtil.post<GuardStatus>(base + path, body, body ? JSON_BODY : {});
      if (!msg?.success || !msg.obj) throw new Error(msg?.msg || 'Failed');
      return wholeStatus(msg.obj);
    },
    onSuccess: (next) => {
      queryClient.setQueryData(queryKey, next);
      setEdit(null);
    },
  });
  const run = async (path: string, body?: unknown) => {
    try {
      await action.mutateAsync({ path, body });
      return true;
    } catch {
      return false; // HttpUtil has already told the admin what went wrong
    }
  };

  // The countdown: what the host said was left when the status came, less the browser's own time since, so that the clock of the
  // browser and that of the host never have to agree. A tick a second keeps it moving while a change waits.
  const pending = status?.pending ?? null;
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!pending) return undefined;
    const tick = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(tick);
  }, [pending]);
  const secondsLeft = pending
    ? Math.max(0, Math.ceil((pending.remainingMs - Math.max(0, now - query.dataUpdatedAt)) / 1000))
    : 0;

  return {
    status,
    loading: query.isPending,
    loadError: query.isError ? query.error.message : null,
    retry: () => void query.refetch(),
    rows,
    selected,
    dirty,
    busy: action.isPending || previewMutation.isPending,
    plan,
    secondsLeft,
    toggle,
    preview: () => previewMutation.mutate(),
    apply: () => run('/apply', { ports: desired }),
    // The same ports that are closed, so that the rules the kernel lost are put in again, less any that is always open.
    reload: () =>
      run('/apply', { ports: (status?.closed ?? []).filter((p) => !alwaysOpen.has(portKey(p))) }),
    confirm: () => run('/confirm'),
    rollback: () => run('/rollback'),
    closePlan: () => setPlan(null),
  };
}
