import { Protocols } from '@/schemas/primitives';

// Protocols whose inbounds can live on a panel node; the form and the clone picker share this. A sidecar protocol runs
// on the node's own panel, which the backend refuses when it is too old. An agent hosts fewer, and tproxy as well.
export const NODE_ELIGIBLE_PROTOCOLS: Readonly<Record<string, true>> = {
  [Protocols.VLESS]: true,
  [Protocols.VMESS]: true,
  [Protocols.TROJAN]: true,
  [Protocols.SHADOWSOCKS]: true,
  [Protocols.HYSTERIA]: true,
  [Protocols.WIREGUARD]: true,
  [Protocols.MTPROTO]: true,
  [Protocols.AMNEZIAWG]: true,
  [Protocols.TUIC]: true,
  [Protocols.MASQUE]: true,
};

// An agent runs Xray alone, with no panel to run a sidecar, so only these reach it, and the Telegram web
// proxy, which the agent serves itself behind the domain of the node's decoy.
const AGENT_ELIGIBLE_PROTOCOLS: Readonly<Record<string, true>> = {
  [Protocols.VLESS]: true,
  [Protocols.VMESS]: true,
  [Protocols.TROJAN]: true,
  [Protocols.SHADOWSOCKS]: true,
  [Protocols.HYSTERIA]: true,
  [Protocols.WIREGUARD]: true,
  [Protocols.TPROXY]: true,
};

export function nodeHostsProtocol(protocol: string, kind?: string): boolean {
  const eligible = kind === 'agent' ? AGENT_ELIGIBLE_PROTOCOLS : NODE_ELIGIBLE_PROTOCOLS;
  return !!eligible[protocol];
}

// Whether a node of some kind may hold an inbound of protocol, which is what needs the node list.
export function someNodeHostsProtocol(protocol: string): boolean {
  return nodeHostsProtocol(protocol, 'panel') || nodeHostsProtocol(protocol, 'agent');
}

// The Telegram web proxy is served under the domain of the node's decoy, so a node without one cannot take it.
export function nodeLacksDecoy(
  protocol: string,
  node: { decoy?: { mode?: string; domain?: string } | null },
): boolean {
  return protocol === Protocols.TPROXY && !(node.decoy?.mode && node.decoy.domain);
}
