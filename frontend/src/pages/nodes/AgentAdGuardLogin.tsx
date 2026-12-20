import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Input, Space, Typography } from 'antd';

import { useNodeMutations } from '@/api/queries/useNodeMutations';
import type { NodeRecord } from '@/api/queries/useNodesQuery';
import { randomPassword } from '@/lib/random-password';
import { nodeDecoyTarget } from '@/lib/xray/node-decoy';
import { DEFAULT_DECOY_PORT } from '@/schemas/node';

const DEFAULT_USER = 'admin';
const MAX_USER_LENGTH = 64;
const MIN_PASSWORD_LENGTH = 8;
const MAX_PASSWORD_LENGTH = 128;

interface AgentAdGuardLoginProps {
  node: NodeRecord;
}

// The account of the AdGuard Home that the agent runs for the decoy of a node. The panel can set it and cannot
// read it back, so a new password shows once, right after it is set.
export default function AgentAdGuardLogin({ node }: AgentAdGuardLoginProps) {
  const { t } = useTranslation();
  const { adguardLogin } = useNodeMutations();
  const current = node.decoyState?.adguardUser ?? '';
  const [typedUser, setTypedUser] = useState<string | null>(null);
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [busy, setBusy] = useState(false);
  const [applied, setApplied] = useState<{ user: string; password: string } | null>(null);
  const target = nodeDecoyTarget(node);

  // The name a change has just set is the one that signs in now, whatever the node last reported.
  const signsIn = applied?.user ?? current;
  const shownUser = typedUser ?? (signsIn || DEFAULT_USER);
  const user = shownUser.trim();
  const ready =
    user.length > 0 &&
    user.length <= MAX_USER_LENGTH &&
    password.length >= MIN_PASSWORD_LENGTH &&
    password.length <= MAX_PASSWORD_LENGTH;

  async function apply() {
    if (node.id == null) return;
    setBusy(true);
    try {
      const msg = await adguardLogin(node.id, user, password);
      if (msg?.success) {
        setApplied({ user, password });
        setPassword('');
        setTypedUser(null);
        setShowPassword(false);
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <Space orientation="vertical" size={8} style={{ width: '100%', marginBottom: 16 }}>
      <Typography.Text strong>{t('pages.nodes.agent.adguard.title')}</Typography.Text>
      <Typography.Text type="secondary">{t('pages.nodes.agent.adguard.lead')}</Typography.Text>

      {signsIn ? (
        <Typography.Text type="secondary">
          {t('pages.nodes.agent.adguard.current')}
          {': '}
          <Typography.Text code copyable>
            {signsIn}
          </Typography.Text>
        </Typography.Text>
      ) : (
        <Alert type="info" showIcon title={t('pages.nodes.agent.adguard.notInstalled')} />
      )}

      {target && (
        <>
          <Typography.Text type="secondary">
            {t('pages.nodes.agent.adguard.doh')}
            {': '}
            <Typography.Text code copyable>
              {`https://${target.serverName}/dns-query`}
            </Typography.Text>
          </Typography.Text>
          <Typography.Text type="secondary">
            {t('pages.nodes.agent.adguard.reach', { port: node.decoy?.port || DEFAULT_DECOY_PORT })}
          </Typography.Text>
        </>
      )}

      <Space wrap>
        <Input
          value={shownUser}
          style={{ width: 180 }}
          maxLength={MAX_USER_LENGTH}
          aria-label={t('pages.nodes.agent.adguard.user')}
          placeholder={t('pages.nodes.agent.adguard.user')}
          autoComplete="off"
          onChange={(e) => setTypedUser(e.target.value)}
        />
        <Input.Password
          value={password}
          style={{ width: 240 }}
          maxLength={MAX_PASSWORD_LENGTH}
          aria-label={t('pages.nodes.agent.adguard.password')}
          placeholder={t('pages.nodes.agent.adguard.password')}
          autoComplete="new-password"
          visibilityToggle={{ visible: showPassword, onVisibleChange: setShowPassword }}
          onChange={(e) => setPassword(e.target.value)}
        />
        <Button
          onClick={() => {
            setPassword(randomPassword());
            setShowPassword(true);
          }}
        >
          {t('pages.nodes.agent.adguard.generate')}
        </Button>
        <Button type="primary" loading={busy} disabled={!ready} onClick={apply}>
          {t('pages.nodes.agent.adguard.apply')}
        </Button>
      </Space>

      {applied && (
        <Alert
          type="success"
          showIcon
          title={t('pages.nodes.agent.adguard.applied')}
          description={
            <Space orientation="vertical" size={2}>
              <Typography.Text>
                {t('pages.nodes.agent.adguard.user')}
                {': '}
                <Typography.Text code copyable>
                  {applied.user}
                </Typography.Text>
              </Typography.Text>
              <Typography.Text>
                {t('pages.nodes.agent.adguard.shownPassword')}
                {': '}
                <Typography.Text code copyable>
                  {applied.password}
                </Typography.Text>
              </Typography.Text>
            </Space>
          }
        />
      )}
    </Space>
  );
}
