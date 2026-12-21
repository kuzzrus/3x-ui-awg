import { useTranslation } from 'react-i18next';
import { Tag, Tooltip } from 'antd';

import type { TproxyEngine } from '@/api/queries/useTproxyEnginesQuery';

const REASON_TEXT: Record<string, string> = {
  noClients: 'pages.inbounds.tproxyEngine.noClients',
  noDomain: 'pages.inbounds.tproxyEngine.noDomain',
  noDecoy: 'pages.inbounds.tproxyEngine.noDecoy',
  notStarted: 'pages.inbounds.tproxyEngine.notStarted',
  nodeUnreported: 'pages.inbounds.tproxyEngine.nodeUnreported',
};

interface TproxyEngineTagProps {
  engine: TproxyEngine;
}

// An engine with no client is stopped by design, one that is only about to start is not yet a failure.
function stoppedColor(reason: string | undefined): string | undefined {
  if (reason === 'notStarted' || reason === 'nodeUnreported') return 'orange';
  if (reason === 'noClients') return undefined;
  return 'red';
}

// Whether the engine of a Telegram web proxy inbound runs, and what the admin can do when it does not.
export function TproxyEngineTag({ engine }: TproxyEngineTagProps) {
  const { t } = useTranslation();

  if (engine.running) {
    const tag = <Tag color="green">{t('pages.inbounds.tproxyEngine.running')}</Tag>;
    if (!engine.detail) return tag;
    return (
      <Tooltip title={t('pages.inbounds.tproxyEngine.lastStartFailed', { detail: engine.detail })}>
        {tag}
      </Tooltip>
    );
  }

  const key = engine.reason ? REASON_TEXT[engine.reason] : undefined;
  const why = key ? t(key) : engine.detail;
  return (
    <Tooltip title={why}>
      <Tag color={stoppedColor(engine.reason)}>{t('pages.inbounds.tproxyEngine.stopped')}</Tag>
    </Tooltip>
  );
}
