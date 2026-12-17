import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useFormContext, useWatch } from 'react-hook-form';
import {
  Alert,
  Button,
  Divider,
  Form,
  Input,
  InputNumber,
  Modal,
  Segmented,
  Select,
  Space,
  Switch,
  Typography,
} from 'antd';
import {
  RadarChartOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
  ToolOutlined,
} from '@ant-design/icons';

import { FormField } from '@/components/form/rhf';
import {
  CPS_SLOTS,
  I1_PROFILE_CHOICES,
  type CpsSlot,
  type I1ProfileChoice,
} from '@/lib/xray/i1Generators';
import { AWG_VERSION_2, AWG_VERSION_3 } from '@/schemas/protocols/inbound/amneziawg';
import AwgDiagnosticsModal from '@/pages/inbounds/form/AwgDiagnosticsModal';
import { useAmneziawgKernelReadiness } from '@/api/queries/useAmneziawgKernelReadiness';
import {
  AWG_CLIENT_VERSIONS,
  type AwgClientVersion,
  awgClientVersion,
  generateAwgObfuscation,
} from '@/lib/xray/amneziawg-obfuscation';

interface AmneziawgFieldsProps {
  awgPubKey: string;
  inboundId: number | null;
  regenInboundAwg: () => void;
  regenInboundAwgHeaderProtectionKey: () => void;
  regenInboundAwgContentPaddingAddition: () => void;
  onAwgVersionChange: (version: string) => void;
  regenInboundAwgRekeyAfterTime: () => void;
  regenInboundAwgRekeyTimeout: () => void;
  regenInboundAwgRejectAfterTime: () => void;
  regenInboundAwgKeepaliveTimeout: () => void;
  regenInboundAwgMaxHandshakeAttempts: () => void;
  // One mimicry-profile choice per CPS slot (i1-i5) -- keyed by CpsSlot so a
  // single generate row (see the CPS_SLOTS.map below) covers all five.
  cpsProfiles: Record<CpsSlot, I1ProfileChoice>;
  onCpsProfileChange: (slot: CpsSlot, profile: I1ProfileChoice) => void;
  onRegenCps: (slot: CpsSlot) => void;
  quicCapturing: boolean;
  onQuicCapture: (host: string, slot: CpsSlot) => void;
  onQuicCaptureAll: (host: string) => void;
  /** The inbound is already saved, so its clients hold configs with the current parameters. */
  editing: boolean;
}

export default function AmneziawgFields({
  awgPubKey,
  inboundId,
  regenInboundAwg,
  regenInboundAwgHeaderProtectionKey,
  regenInboundAwgContentPaddingAddition,
  onAwgVersionChange,
  regenInboundAwgRekeyAfterTime,
  regenInboundAwgRekeyTimeout,
  regenInboundAwgRejectAfterTime,
  regenInboundAwgKeepaliveTimeout,
  regenInboundAwgMaxHandshakeAttempts,
  cpsProfiles,
  onCpsProfileChange,
  onRegenCps,
  quicCapturing,
  onQuicCapture,
  onQuicCaptureAll,
  editing,
}: AmneziawgFieldsProps) {
  const { t } = useTranslation();
  const [diagnosticsOpen, setDiagnosticsOpen] = useState(false);
  const [quicCaptureHost, setQuicCaptureHost] = useState('');
  const [quicCaptureSlot, setQuicCaptureSlot] = useState<CpsSlot>('i1');
  const uid = useId();
  const [modal, modalContextHolder] = Modal.useModal();
  const kernelModeOn = useWatch({ name: 'settings.server.kernelMode' });
  const nodeId = useWatch({ name: 'nodeId' }) as number | null | undefined;
  const remoteTarget = typeof nodeId === 'number';
  const { formState, setValue } = useFormContext();
  const clientVersion = awgClientVersion(useWatch({ name: 'settings.server' }));
  const regenerateObfuscation = (version: AwgClientVersion) => {
    const apply = () => {
      for (const [field, value] of Object.entries(generateAwgObfuscation(version))) {
        setValue(`settings.server.${field}`, value);
      }
      // The save checks the declared ceiling against the fields it finds (ValidateAwgVersion), so
      // a set with 3.x lines raises it and an older one lowers it.
      setValue('settings.server.awgVersion', version === '3.1' ? AWG_VERSION_3 : AWG_VERSION_2);
    };
    if (!editing) {
      apply();
      return;
    }
    modal.confirm({
      title: t('pages.xray.amneziawg.regenerateConfirmTitle'),
      content: t('pages.xray.amneziawg.regenerateConfirmContent'),
      okText: t('regenerate'),
      okType: 'danger',
      cancelText: t('cancel'),
      onOk: apply,
    });
  };
  const { data: readiness } = useAmneziawgKernelReadiness(!remoteTarget);
  const hostReady = remoteTarget || readiness?.ready !== false;
  // The master can probe only its local host; a remote node checks on apply.
  const savedKernelMode = Boolean(
    (formState.defaultValues as { settings?: { server?: { kernelMode?: boolean } } } | undefined)
      ?.settings?.server?.kernelMode,
  );
  const toggleDisabled = !hostReady && !savedKernelMode;
  return (
    <>
      {modalContextHolder}
      <Form.Item htmlFor={`${uid}-privateKey`} label={t('pages.xray.amneziawg.privateKey')}>
        <Space.Compact block>
          <FormField name={['settings', 'server', 'privateKey']} noStyle>
            <Input id={`${uid}-privateKey`} style={{ width: 'calc(100% - 32px)' }} />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwg}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item htmlFor={`${uid}-publicKey`} label={t('pages.xray.amneziawg.publicKey')}>
        <Input id={`${uid}-publicKey`} value={awgPubKey} disabled />
      </Form.Item>
      <Form.Item
        label={t('pages.xray.amneziawg.diagnostics')}
        tooltip={t('pages.xray.amneziawg.diagnosticsHint')}
      >
        <Button
          icon={<ToolOutlined aria-hidden />}
          disabled={!inboundId}
          onClick={() => setDiagnosticsOpen(true)}
        >
          {t('pages.xray.amneziawg.diagnosticsOpen')}
        </Button>
      </Form.Item>
      {inboundId && (
        <AwgDiagnosticsModal
          open={diagnosticsOpen}
          onClose={() => setDiagnosticsOpen(false)}
          inboundId={inboundId}
        />
      )}
      <FormField
        name={['settings', 'server', 'subnetIp']}
        label={t('pages.xray.amneziawg.subnetIp')}
      >
        <Input placeholder="10.8.1.0" />
      </FormField>
      <FormField
        name={['settings', 'server', 'subnetCidr']}
        label={t('pages.xray.amneziawg.subnetCidr')}
      >
        <InputNumber min={1} max={32} style={{ width: '100%' }} />
      </FormField>
      <FormField
        name={['settings', 'server', 'mtu']}
        label={t('pages.xray.amneziawg.mtu')}
        tooltip={t('pages.xray.amneziawg.mtuHint')}
      >
        <InputNumber style={{ width: '100%' }} />
      </FormField>
      <FormField
        name={['settings', 'server', 'primaryDns']}
        label={t('pages.xray.amneziawg.primaryDns')}
      >
        <Input placeholder="8.8.8.8" />
      </FormField>
      <FormField
        name={['settings', 'server', 'secondaryDns']}
        label={t('pages.xray.amneziawg.secondaryDns')}
      >
        <Input placeholder="8.8.4.4" />
      </FormField>
      <FormField
        name={['settings', 'server', 'clientAllowedIPs']}
        label={t('pages.inbounds.info.clientAllowedIPs')}
        extra={t('pages.inbounds.info.clientAllowedIPsHint')}
      >
        <Input placeholder="0.0.0.0/0, ::/0" />
      </FormField>
      <FormField
        name={['settings', 'server', 'externalInterface']}
        label={t('pages.xray.amneziawg.externalInterface')}
        tooltip={t('pages.xray.amneziawg.externalInterfaceHint')}
      >
        <Input placeholder="eth0" />
      </FormField>
      <FormField
        name={['settings', 'server', 'ipv6Enabled']}
        label={t('pages.xray.amneziawg.ipv6Enabled')}
        valueProp="checked"
      >
        <Switch />
      </FormField>
      <FormField
        name={['settings', 'server', 'ipv6Subnet']}
        label={t('pages.xray.amneziawg.ipv6Subnet')}
        tooltip={t('pages.xray.amneziawg.ipv6SubnetHint')}
      >
        <Input placeholder="fd86:ea04:1115::/64" />
      </FormField>
      <FormField
        name={['settings', 'server', 'ipv6ExternalInterface']}
        label={t('pages.xray.amneziawg.ipv6ExternalInterface')}
        tooltip={t('pages.xray.amneziawg.ipv6ExternalInterfaceHint')}
      >
        <Input placeholder="eth0" />
      </FormField>
      <Form.Item
        label={t('pages.xray.amneziawg.obfuscation')}
        tooltip={t('pages.xray.amneziawg.obfuscationHint')}
        extra={
          <span id={`${uid}-clientVersionHint`}>{t('pages.xray.amneziawg.clientVersionHint')}</span>
        }
      >
        <Space wrap>
          <Segmented<AwgClientVersion>
            aria-label={t('pages.xray.amneziawg.clientVersion')}
            aria-describedby={`${uid}-clientVersionHint`}
            value={clientVersion}
            onChange={regenerateObfuscation}
            options={[...AWG_CLIENT_VERSIONS]}
          />
          <Button
            icon={<ReloadOutlined aria-hidden />}
            onClick={() => regenerateObfuscation(clientVersion)}
          >
            {t('pages.xray.amneziawg.regenerateObfuscation')}
          </Button>
        </Space>
      </Form.Item>
      <FormField name={['settings', 'server', 'jc']} label={t('pages.xray.amneziawg.jc')}>
        <InputNumber min={0} style={{ width: '100%' }} />
      </FormField>
      <FormField name={['settings', 'server', 'jmin']} label={t('pages.xray.amneziawg.jmin')}>
        <InputNumber min={0} style={{ width: '100%' }} />
      </FormField>
      <FormField name={['settings', 'server', 'jmax']} label={t('pages.xray.amneziawg.jmax')}>
        <InputNumber min={0} style={{ width: '100%' }} />
      </FormField>
      <FormField name={['settings', 'server', 's1']} label={t('pages.xray.amneziawg.s1')}>
        <InputNumber min={0} max={1552} style={{ width: '100%' }} />
      </FormField>
      <FormField name={['settings', 'server', 's2']} label={t('pages.xray.amneziawg.s2')}>
        <InputNumber min={0} max={1608} style={{ width: '100%' }} />
      </FormField>
      <FormField name={['settings', 'server', 's3']} label={t('pages.xray.amneziawg.s3')}>
        <InputNumber min={0} max={1636} style={{ width: '100%' }} />
      </FormField>
      <FormField name={['settings', 'server', 's4']} label={t('pages.xray.amneziawg.s4')}>
        <InputNumber min={0} max={32} style={{ width: '100%' }} />
      </FormField>
      <FormField
        name={['settings', 'server', 'h1']}
        label={t('pages.xray.amneziawg.h1')}
        tooltip={t('pages.xray.amneziawg.hHint')}
      >
        <Input placeholder="1 or 100-800" />
      </FormField>
      <FormField name={['settings', 'server', 'h2']} label={t('pages.xray.amneziawg.h2')}>
        <Input placeholder="2 or 100-800" />
      </FormField>
      <FormField name={['settings', 'server', 'h3']} label={t('pages.xray.amneziawg.h3')}>
        <Input placeholder="3 or 100-800" />
      </FormField>
      <FormField name={['settings', 'server', 'h4']} label={t('pages.xray.amneziawg.h4')}>
        <Input placeholder="4 or 100-800" />
      </FormField>
      <Form.Item
        htmlFor={`${uid}-quic-host`}
        label={t('pages.xray.amneziawg.quicCapture')}
        tooltip={t('pages.xray.amneziawg.quicCaptureHint')}
      >
        <Space orientation="vertical" style={{ width: '100%' }} size={8}>
          <Input
            id={`${uid}-quic-host`}
            value={quicCaptureHost}
            onChange={(e) => setQuicCaptureHost(e.target.value)}
            placeholder="www.google.com"
          />
          <Space.Compact block style={{ display: 'flex' }}>
            <Select
              aria-label={t('pages.xray.amneziawg.quicCaptureSlot')}
              value={quicCaptureSlot}
              onChange={setQuicCaptureSlot}
              style={{ width: 90 }}
              options={CPS_SLOTS.map((slot) => ({ value: slot, label: slot.toUpperCase() }))}
            />
            <Button
              loading={quicCapturing}
              icon={<RadarChartOutlined aria-hidden />}
              onClick={() => onQuicCapture(quicCaptureHost, quicCaptureSlot)}
              style={{ flex: 1 }}
            >
              {t('pages.xray.amneziawg.quicCaptureButton')}
            </Button>
            <Button
              loading={quicCapturing}
              icon={<ThunderboltOutlined aria-hidden />}
              onClick={() => onQuicCaptureAll(quicCaptureHost)}
              style={{ flex: 1 }}
            >
              {t('pages.xray.amneziawg.quicCaptureAllButton')}
            </Button>
          </Space.Compact>
        </Space>
      </Form.Item>
      {CPS_SLOTS.map((slot, index) => (
        <Form.Item
          key={slot}
          htmlFor={`${uid}-${slot}`}
          label={t(`pages.xray.amneziawg.${slot}`)}
          // The first slot explains *which profile to pick and why* (right
          // where the profile Select first appears), the last slot closes
          // the group with the "AmneziaWG 2.0 only" compatibility note --
          // I2-I4 repeat neither, same "explain once" convention as H1-H4.
          tooltip={
            index === 0
              ? t('pages.xray.amneziawg.i1ProfileGuidance')
              : index === CPS_SLOTS.length - 1
                ? t('pages.xray.amneziawg.i1Hint')
                : undefined
          }
        >
          <Space.Compact block style={{ display: 'flex' }}>
            <Select
              aria-label={t('pages.xray.amneziawg.i1Profile')}
              value={cpsProfiles[slot]}
              onChange={(profile) => onCpsProfileChange(slot, profile)}
              style={{ width: 120 }}
              options={I1_PROFILE_CHOICES.map((profile) => ({
                value: profile,
                label: t(`pages.xray.amneziawg.i1ProfileOptions.${profile}`),
              }))}
            />
            <FormField name={['settings', 'server', slot]} noStyle>
              <Input id={`${uid}-${slot}`} placeholder="<r 64>" style={{ flex: 1 }} />
            </FormField>
            <Button
              aria-label={t('regenerate')}
              icon={<ReloadOutlined aria-hidden />}
              onClick={() => onRegenCps(slot)}
            />
          </Space.Compact>
        </Form.Item>
      ))}
      <Divider style={{ margin: '0 0 14px 0' }}>{t('pages.xray.amneziawg.awg3Advanced')}</Divider>
      <FormField
        name={['settings', 'server', 'awgVersion']}
        label={t('pages.xray.amneziawg.awgVersion')}
        tooltip={t('pages.xray.amneziawg.awgVersionHint')}
        onAfterChange={(value) => onAwgVersionChange(value as string)}
      >
        <Select
          options={[
            { value: AWG_VERSION_2, label: t('pages.xray.amneziawg.awgVersionOptions.2') },
            { value: AWG_VERSION_3, label: t('pages.xray.amneziawg.awgVersionOptions.3') },
          ]}
        />
      </FormField>
      <Form.Item
        htmlFor={`${uid}-hpk`}
        label={t('pages.xray.amneziawg.headerProtectionKey')}
        tooltip={t('pages.xray.amneziawg.headerProtectionKeyHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'headerProtectionKey']} noStyle>
            <Input id={`${uid}-hpk`} style={{ width: 'calc(100% - 32px)' }} />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgHeaderProtectionKey}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item
        htmlFor={`${uid}-content-padding`}
        label={t('pages.xray.amneziawg.contentPaddingAddition')}
        tooltip={t('pages.xray.amneziawg.contentPaddingAdditionHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'contentPaddingAddition']} noStyle>
            <Input
              id={`${uid}-content-padding`}
              placeholder="0 or 50-100"
              style={{ width: 'calc(100% - 32px)' }}
            />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgContentPaddingAddition}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item
        htmlFor={`${uid}-rekey-after`}
        label={t('pages.xray.amneziawg.rekeyAfterTime')}
        tooltip={t('pages.xray.amneziawg.rekeyAfterTimeHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'rekeyAfterTime']} noStyle>
            <Input
              id={`${uid}-rekey-after`}
              placeholder="120 or 118-135"
              style={{ width: 'calc(100% - 32px)' }}
            />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgRekeyAfterTime}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item
        htmlFor={`${uid}-rekey-timeout`}
        label={t('pages.xray.amneziawg.rekeyTimeout')}
        tooltip={t('pages.xray.amneziawg.rekeyTimeoutHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'rekeyTimeout']} noStyle>
            <Input
              id={`${uid}-rekey-timeout`}
              placeholder="5 or 4-8"
              style={{ width: 'calc(100% - 32px)' }}
            />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgRekeyTimeout}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item
        htmlFor={`${uid}-reject-after`}
        label={t('pages.xray.amneziawg.rejectAfterTime')}
        tooltip={t('pages.xray.amneziawg.rejectAfterTimeHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'rejectAfterTime']} noStyle>
            <Input
              id={`${uid}-reject-after`}
              placeholder="180 or 175-190"
              style={{ width: 'calc(100% - 32px)' }}
            />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgRejectAfterTime}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item
        htmlFor={`${uid}-keepalive-timeout`}
        label={t('pages.xray.amneziawg.keepaliveTimeout')}
        tooltip={t('pages.xray.amneziawg.keepaliveTimeoutHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'keepaliveTimeout']} noStyle>
            <Input
              id={`${uid}-keepalive-timeout`}
              placeholder="10 or 9-17"
              style={{ width: 'calc(100% - 32px)' }}
            />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgKeepaliveTimeout}
          />
        </Space.Compact>
      </Form.Item>
      <Form.Item
        htmlFor={`${uid}-max-handshake`}
        label={t('pages.xray.amneziawg.maxHandshakeAttempts')}
        tooltip={t('pages.xray.amneziawg.maxHandshakeAttemptsHint')}
      >
        <Space.Compact block>
          <FormField name={['settings', 'server', 'maxHandshakeAttempts']} noStyle>
            <Input
              id={`${uid}-max-handshake`}
              placeholder="18 or 15-22"
              style={{ width: 'calc(100% - 32px)' }}
            />
          </FormField>
          <Button
            aria-label={t('regenerate')}
            icon={<ReloadOutlined aria-hidden />}
            onClick={regenInboundAwgMaxHandshakeAttempts}
          />
        </Space.Compact>
      </Form.Item>
      <FormField
        name={['settings', 'server', 'randomTrailers']}
        label={t('pages.xray.amneziawg.randomTrailers')}
        tooltip={t('pages.xray.amneziawg.randomTrailersHint')}
        valueProp="checked"
      >
        <Switch />
      </FormField>
      <FormField
        name={['settings', 'server', 'disableCookies']}
        label={t('pages.xray.amneziawg.disableCookies')}
        tooltip={t('pages.xray.amneziawg.disableCookiesHint')}
        valueProp="checked"
      >
        <Switch />
      </FormField>
      {!kernelModeOn && (
        <FormField
          name={['settings', 'server', 'routeBetweenClients']}
          label={t('pages.xray.amneziawg.routeBetweenClients')}
          tooltip={t('pages.xray.amneziawg.routeBetweenClientsHint')}
          valueProp="checked"
        >
          <Switch />
        </FormField>
      )}
      <FormField
        name={['settings', 'server', 'kernelMode']}
        label={t('pages.xray.amneziawg.kernelMode')}
        extra={t('pages.xray.amneziawg.kernelModeHint')}
        valueProp="checked"
      >
        <Switch disabled={toggleDisabled} />
      </FormField>
      {!hostReady && (
        <Alert
          type={kernelModeOn ? 'warning' : 'info'}
          showIcon
          title={t('pages.xray.amneziawg.kernelUnavailable')}
          description={
            <>
              <ul style={{ margin: '0 0 8px', paddingInlineStart: 20 }}>
                {(readiness?.blockers ?? []).map((b) => (
                  <li key={`${b.code}:${b.detail ?? ''}`}>
                    {t(`pages.xray.amneziawg.kernelBlocker.${b.code}`, {
                      defaultValue: b.code,
                    })}
                    {b.detail ? ` (${b.detail})` : ''}
                  </li>
                ))}
              </ul>
              {readiness?.installCommand ? (
                <Typography.Paragraph
                  copyable={{ text: readiness.installCommand }}
                  code
                  style={{ marginBottom: 0 }}
                >
                  {readiness.installCommand}
                </Typography.Paragraph>
              ) : null}
            </>
          }
        />
      )}
    </>
  );
}
