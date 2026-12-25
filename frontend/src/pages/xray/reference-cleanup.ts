import type { XraySettingsValue } from '@/hooks/useXraySetting';
import type { BalancerObject, RuleObject } from '@/schemas/routing';
import { NODES_SELECTOR, syncObservatories } from './balancers/balancer-helpers';
import {
  balancerTagFromLoopback,
  hasLoopbackInboundTag,
  removeBalancerLoopback,
} from './balancers/balancer-loopback';

/**
 * Reference cleanup for the Xray-config blob: when an outbound or balancer is
 * deleted, routing rules and balancers that point at it must be repaired in the
 * same edit, or the saved config breaks the core (a dangling balancerTag stops
 * Router.Init; a dangling outboundTag black-holes matched traffic).
 *
 * Keep/drop a rule by its destination: after the deletion, a rule that still has
 * an outboundTag or balancerTag is kept (the dead reference is dropped); a rule
 * left with neither is removed, since a destination-less rule black-holes the
 * traffic it matches. Deleting an outbound cascades: if it empties a balancer's
 * selector, that balancer is removed too, and its rules are repaired the same way.
 */

export type RuleFate = 'removed' | 'modified';

export interface RuleImpact {
  index: number;
  label: string;
  fate: RuleFate;
  keeps?: string;
}

export interface BalancerImpact {
  tag: string;
  reason:
    | 'selectorEmptied'
    | 'selectorNarrowed'
    | 'fallbackCleared'
    | 'fallbackPromoted'
    | 'secondFallbackCleared';
  /** The second fallback that takes the first one's place. */
  to?: string;
}

/** What a deletion changes besides the entry itself: whatever `applyCleanup` rewrites must be listed, or the dialog hides it. */
export interface DeletionImpact {
  rules: RuleImpact[];
  balancers: BalancerImpact[];
  observatory: boolean;
  burst: boolean;
  chains: string[];
}

const emptyImpact = (): DeletionImpact => ({
  rules: [],
  balancers: [],
  observatory: false,
  burst: false,
  chains: [],
});

function ruleList(tt: XraySettingsValue): RuleObject[] {
  const r = tt.routing?.rules;
  return Array.isArray(r) ? r : [];
}

function balancerList(tt: XraySettingsValue): BalancerObject[] {
  const b = tt.routing?.balancers;
  return Array.isArray(b) ? b : [];
}

function outboundTagAt(tt: XraySettingsValue, index: number): string {
  const o = tt.outbounds?.[index];
  return typeof o?.tag === 'string' ? o.tag : '';
}

function balancerTagAt(tt: XraySettingsValue, index: number): string {
  const b = balancerList(tt)[index];
  return typeof b?.tag === 'string' ? b.tag : '';
}

// The rule that a loopback fallback makes is the panel's own: the routing tab hides it, and it goes with the loopback.
const isLoopbackRule = (rule: RuleObject | undefined): boolean =>
  hasLoopbackInboundTag(rule?.inboundTag);

// A rule without a ruleTag is numbered as the routing tab numbers it, among the rules that it shows.
function ruleLabel(rule: RuleObject, rules: RuleObject[], index: number): string {
  const tag = typeof rule.ruleTag === 'string' ? rule.ruleTag.trim() : '';
  return tag || `#${rules.slice(0, index + 1).filter((r) => !isLoopbackRule(r)).length}`;
}

// An entry without a tag is named by its position, as a rule without a ruleTag is.
const nameOf = (tag: unknown, index: number): string =>
  typeof tag === 'string' && tag !== '' ? tag : `#${index + 1}`;

const hasNodes = (b: BalancerObject): boolean => (b.nodeMembers?.nodeIds?.length ?? 0) > 0;

/** Balancers whose selector is left empty once `removedOutbounds` are gone, and that have no nodes to go on with. */
function balancersEmptiedBy(tt: XraySettingsValue, removedOutbounds: Set<string>): string[] {
  if (removedOutbounds.size === 0) return [];
  const emptied: string[] = [];
  for (const b of balancerList(tt)) {
    const tag = typeof b?.tag === 'string' ? b.tag : '';
    if (tag === '' || hasNodes(b)) continue;
    const selector = Array.isArray(b?.selector) ? b.selector : [];
    if (selector.length === 0) continue;
    if (selector.every((s) => removedOutbounds.has(s))) emptied.push(tag);
  }
  return emptied;
}

/** Balancers that survive but that `applyCleanup` rewrites: an entry leaves the selector, or the fallback that named it is cleared. */
function balancersEditedBy(
  tt: XraySettingsValue,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): BalancerImpact[] {
  const edited: BalancerImpact[] = [];
  balancerList(tt).forEach((b, index) => {
    if (!b || removedBalancers.has(b.tag)) return;
    const tag = nameOf(b.tag, index);
    if (Array.isArray(b.selector) && b.selector.some((s) => removedOutbounds.has(s))) {
      edited.push({ tag, reason: 'selectorNarrowed' });
    }
    const rewrite = fallbackRewrite(b, removedOutbounds, removedBalancers);
    if (rewrite) {
      const { reason, fallbackTag } = rewrite;
      edited.push(
        reason === 'fallbackPromoted' ? { tag, reason, to: fallbackTag } : { tag, reason },
      );
    }
  });
  return edited;
}

/** Outbounds that survive but dialed through a removed one: `applyCleanup` drops the `dialerProxy` from their sockopt. */
function chainsBrokenBy(tt: XraySettingsValue, removedOutbounds: Set<string>): string[] {
  const broken: string[] = [];
  const outbounds = Array.isArray(tt.outbounds) ? tt.outbounds : [];
  outbounds.forEach((o, index) => {
    if (typeof o?.tag === 'string' && removedOutbounds.has(o.tag)) return;
    const dialerProxy = (o as { streamSettings?: { sockopt?: { dialerProxy?: string } } } | null)
      ?.streamSettings?.sockopt?.dialerProxy;
    if (typeof dialerProxy === 'string' && removedOutbounds.has(dialerProxy)) {
      broken.push(nameOf(o?.tag, index));
    }
  });
  return broken;
}

/**
 * Single source of truth for how a deletion affects one rule, shared by the
 * preview (`ruleImpacts`) and the mutation (`applyCleanup`) so the two can never
 * disagree. Returns null when the rule is untouched; otherwise `keeps` names the
 * surviving destination, or is '' when none remains and the rule must be dropped.
 */
function classifyRule(
  rule: RuleObject,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): { losesOut: boolean; losesBal: boolean; keeps: string } | null {
  const out = typeof rule?.outboundTag === 'string' ? rule.outboundTag : '';
  const bal = typeof rule?.balancerTag === 'string' ? rule.balancerTag : '';
  const losesOut = out !== '' && removedOutbounds.has(out);
  const losesBal = bal !== '' && removedBalancers.has(bal);
  if (!losesOut && !losesBal) return null;
  const keptOut = out !== '' && !losesOut ? out : '';
  const keptBal = bal !== '' && !losesBal ? bal : '';
  return { losesOut, losesBal, keeps: keptOut || keptBal };
}

function ruleImpacts(
  tt: XraySettingsValue,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): RuleImpact[] {
  const impacts: RuleImpact[] = [];
  const rules = ruleList(tt);
  rules.forEach((rule, index) => {
    if (isLoopbackRule(rule)) return;
    const verdict = classifyRule(rule, removedOutbounds, removedBalancers);
    if (!verdict) return;
    const label = ruleLabel(rule, rules, index);
    impacts.push(
      verdict.keeps
        ? { index, label, fate: 'modified', keeps: verdict.keeps }
        : { index, label, fate: 'removed' },
    );
  });
  return impacts;
}

// A balancer loses its fallback when it is a removed outbound or the loopback of a removed one.
function losesFallback(
  b: BalancerObject,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): boolean {
  const fallback = typeof b?.fallbackTag === 'string' ? b.fallbackTag : '';
  if (removedOutbounds.has(fallback)) return true;
  const target = balancerTagFromLoopback(fallback);
  return target !== null && removedBalancers.has(target);
}

// How a deletion rewrites a balancer's fallbacks, if it does: the second one moves up when only the first one goes.
// Either way no second one is left, and `fallbackTag` is what the balancer falls back to afterwards.
function fallbackRewrite(
  b: BalancerObject,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): { fallbackTag: string; reason: BalancerImpact['reason'] } | null {
  const first = typeof b?.fallbackTag === 'string' ? b.fallbackTag : '';
  const second = typeof b?.fallbackTag2 === 'string' ? b.fallbackTag2 : '';
  const losesSecond = second !== '' && removedOutbounds.has(second);
  if (losesFallback(b, removedOutbounds, removedBalancers)) {
    return second && !losesSecond
      ? { fallbackTag: second, reason: 'fallbackPromoted' }
      : { fallbackTag: '', reason: 'fallbackCleared' };
  }
  return losesSecond ? { fallbackTag: first, reason: 'secondFallbackCleared' } : null;
}

function applyCleanup(
  tt: XraySettingsValue,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): void {
  if (tt.routing && Array.isArray(tt.routing.rules)) {
    const next: RuleObject[] = [];
    for (const rule of tt.routing.rules) {
      const verdict = classifyRule(rule, removedOutbounds, removedBalancers);
      if (!verdict) {
        next.push(rule);
        continue;
      }
      if (verdict.losesOut) delete rule.outboundTag;
      if (verdict.losesBal) delete rule.balancerTag;
      if (verdict.keeps) next.push(rule);
    }
    tt.routing.rules = next;
  }

  if (tt.routing && Array.isArray(tt.routing.balancers)) {
    const survivors: BalancerObject[] = [];
    for (const balancer of tt.routing.balancers) {
      if (!balancer) continue;
      if (removedBalancers.has(balancer.tag)) continue;
      if (removedOutbounds.size > 0 && Array.isArray(balancer.selector)) {
        balancer.selector = balancer.selector.filter((s) => !removedOutbounds.has(s));
        if (balancer.selector.length === 0 && hasNodes(balancer)) {
          balancer.selector = [NODES_SELECTOR];
        }
      }
      const rewrite = fallbackRewrite(balancer, removedOutbounds, removedBalancers);
      if (rewrite) {
        balancer.fallbackTag = rewrite.fallbackTag;
        delete balancer.fallbackTag2;
      }
      survivors.push(balancer);
    }
    tt.routing.balancers = survivors;
  }

  if (removedOutbounds.size > 0 && Array.isArray(tt.outbounds)) {
    tt.outbounds = tt.outbounds.filter(
      (o) => !(typeof o?.tag === 'string' && removedOutbounds.has(o.tag)),
    );
    for (const outbound of tt.outbounds) {
      const sockopt = (outbound as { streamSettings?: { sockopt?: { dialerProxy?: string } } })
        ?.streamSettings?.sockopt;
      if (
        sockopt &&
        typeof sockopt.dialerProxy === 'string' &&
        removedOutbounds.has(sockopt.dialerProxy)
      ) {
        delete sockopt.dialerProxy;
      }
    }
  }

  // The panel hides loopbacks, so the cascade has to take a removed balancer's along with it.
  for (const tag of removedBalancers) removeBalancerLoopback(tt, tag);

  syncObservatories(tt);
}

function observersRemovedBy(
  tt: XraySettingsValue,
  removedOutbounds: Set<string>,
  removedBalancers: Set<string>,
): { observatory: boolean; burst: boolean } {
  const hadObservatory = !!tt.observatory;
  const hadBurst = !!tt.burstObservatory;
  if (!hadObservatory && !hadBurst) return { observatory: false, burst: false };
  const clone = JSON.parse(JSON.stringify(tt)) as XraySettingsValue;
  applyCleanup(clone, removedOutbounds, removedBalancers);
  return {
    observatory: hadObservatory && !clone.observatory,
    burst: hadBurst && !clone.burstObservatory,
  };
}

export function planBalancerDeletion(tt: XraySettingsValue, index: number): DeletionImpact {
  const tag = balancerTagAt(tt, index);
  if (!tag) return emptyImpact();
  const removedOutbounds = new Set<string>();
  const removedBalancers = new Set([tag]);
  const obs = observersRemovedBy(tt, removedOutbounds, removedBalancers);
  return {
    rules: ruleImpacts(tt, removedOutbounds, removedBalancers),
    balancers: balancersEditedBy(tt, removedOutbounds, removedBalancers),
    observatory: obs.observatory,
    burst: obs.burst,
    chains: [],
  };
}

export function applyBalancerDeletion(tt: XraySettingsValue, index: number): void {
  const tag = balancerTagAt(tt, index);
  if (!tag) {
    if (tt.routing && Array.isArray(tt.routing.balancers)) tt.routing.balancers.splice(index, 1);
    syncObservatories(tt);
    return;
  }
  applyCleanup(tt, new Set<string>(), new Set([tag]));
}

/** Distinct tags of the outbounds at `indices`, ignoring untagged or missing ones. */
function outboundTagsAt(tt: XraySettingsValue, indices: number[]): Set<string> {
  const tags = new Set<string>();
  for (const index of indices) {
    const tag = outboundTagAt(tt, index);
    if (tag) tags.add(tag);
  }
  return tags;
}

/** Impact of deleting several outbounds in one edit; a balancer is removed only if all its targets go. */
export function planOutboundsDeletion(tt: XraySettingsValue, indices: number[]): DeletionImpact {
  const removedOutbounds = outboundTagsAt(tt, indices);
  if (removedOutbounds.size === 0) return emptyImpact();
  const cascaded = balancersEmptiedBy(tt, removedOutbounds);
  const removedBalancers = new Set(cascaded);
  const obs = observersRemovedBy(tt, removedOutbounds, removedBalancers);
  return {
    rules: ruleImpacts(tt, removedOutbounds, removedBalancers),
    balancers: [
      ...cascaded.map((bTag) => ({ tag: bTag, reason: 'selectorEmptied' as const })),
      ...balancersEditedBy(tt, removedOutbounds, removedBalancers),
    ],
    observatory: obs.observatory,
    burst: obs.burst,
    chains: chainsBrokenBy(tt, removedOutbounds),
  };
}

/** The plan for several outbounds and balancers at once: one cascade, with the rule labels of the template as it stands. */
export function planDeletionByTags(
  tt: XraySettingsValue,
  outboundTags: string[],
  balancerTags: string[] = [],
): DeletionImpact {
  const removedOutbounds = new Set(outboundTags.filter(Boolean));
  const named = new Set(balancerTags.filter(Boolean));
  const cascaded = balancersEmptiedBy(tt, removedOutbounds).filter((tag) => !named.has(tag));
  const removedBalancers = new Set([...named, ...cascaded]);
  const obs = observersRemovedBy(tt, removedOutbounds, removedBalancers);
  return {
    ...emptyImpact(),
    rules: ruleImpacts(tt, removedOutbounds, removedBalancers),
    balancers: [
      ...cascaded.map((tag) => ({ tag, reason: 'selectorEmptied' as const })),
      ...balancersEditedBy(tt, removedOutbounds, removedBalancers),
    ],
    observatory: obs.observatory,
    burst: obs.burst,
    chains: chainsBrokenBy(tt, removedOutbounds),
  };
}

export function applyDeletionByTags(
  tt: XraySettingsValue,
  outboundTags: string[],
  balancerTags: string[] = [],
): void {
  const removedOutbounds = new Set(outboundTags.filter(Boolean));
  const removedBalancers = new Set([
    ...balancerTags.filter(Boolean),
    ...balancersEmptiedBy(tt, removedOutbounds),
  ]);
  applyCleanup(tt, removedOutbounds, removedBalancers);
}

export function applyOutboundsDeletion(tt: XraySettingsValue, indices: number[]): void {
  const removedOutbounds = outboundTagsAt(tt, indices);
  // Untagged outbounds have no references to repair: drop them by position, last first.
  if (Array.isArray(tt.outbounds)) {
    const untagged = [...new Set(indices)]
      .filter((index) => index >= 0 && index < tt.outbounds!.length && !outboundTagAt(tt, index))
      .sort((a, b) => b - a);
    for (const index of untagged) tt.outbounds.splice(index, 1);
  }
  const removedBalancers = new Set(balancersEmptiedBy(tt, removedOutbounds));
  applyCleanup(tt, removedOutbounds, removedBalancers);
}

export function planOutboundDeletion(tt: XraySettingsValue, index: number): DeletionImpact {
  return planOutboundsDeletion(tt, [index]);
}

export function applyOutboundDeletion(tt: XraySettingsValue, index: number): void {
  applyOutboundsDeletion(tt, [index]);
}
