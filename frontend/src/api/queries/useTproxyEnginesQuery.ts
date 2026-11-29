import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';

import { TproxyEngineSchema, type TproxyEngine } from '@/generated/zod';
import { HttpUtil } from '@/utils';
import { keys } from '@/api/queryKeys';

export type { TproxyEngine };

// The job that starts the engines ticks every 10 seconds, so a look more often than that would see nothing new.
const POLL_MS = 10_000;

async function fetchTproxyEngines(): Promise<TproxyEngine[]> {
  const msg = await HttpUtil.get('/panel/api/inbounds/tproxyEngines', undefined, { silent: true });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to fetch the Telegram proxy engines');
  return z.array(TproxyEngineSchema).parse(msg.obj ?? []);
}

export function useTproxyEnginesQuery(enabled: boolean) {
  return useQuery({
    queryKey: keys.inbounds.tproxyEngines(),
    queryFn: fetchTproxyEngines,
    enabled,
    refetchInterval: POLL_MS,
  });
}
