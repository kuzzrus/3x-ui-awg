import { z } from 'zod';

export const RuleProtocolSchema = z.enum(['http', 'tls', 'quic', 'bittorrent']);
export type RuleProtocol = z.infer<typeof RuleProtocolSchema>;

const PortValueSchema = z.union([z.number().int().min(0).max(65535), z.string()]);

export const RuleWebhookSchema = z.object({
  url: z.string(),
  deduplication: z.number().int().min(0).optional(),
  headers: z.record(z.string(), z.string()).optional(),
});
export type RuleWebhook = z.infer<typeof RuleWebhookSchema>;

export const RuleObjectSchema = z
  .object({
    type: z.literal('field').default('field'),
    enabled: z.boolean().optional(),
    comment: z.string().optional(),
    nodeTags: z.array(z.string()).optional(),
    domain: z.union([z.array(z.string()), z.string()]).nullish(),
    domains: z.union([z.array(z.string()), z.string()]).nullish(),
    ip: z.union([z.array(z.string()), z.string()]).nullish(),
    port: PortValueSchema.optional(),
    sourcePort: PortValueSchema.optional(),
    localPort: PortValueSchema.optional(),
    network: z.string().optional(),
    sourceIP: z.union([z.array(z.string()), z.string()]).nullish(),
    source: z.union([z.array(z.string()), z.string()]).nullish(),
    localIP: z.array(z.string()).optional(),
    user: z.array(z.string()).optional(),
    vlessRoute: PortValueSchema.optional(),
    inboundTag: z.array(z.string()).optional(),
    protocol: z.array(z.string()).optional(),
    attrs: z.record(z.string(), z.string()).optional(),
    process: z.array(z.string()).optional(),
    localOS: z.array(z.string()).optional(),
    outboundTag: z.string().optional(),
    balancerTag: z.string().optional(),
    ruleTag: z.string().optional(),
    webhook: RuleWebhookSchema.optional(),
  })
  .loose();
export type RuleObject = z.infer<typeof RuleObjectSchema>;

export const BalancerStrategyTypeSchema = z.enum([
  'random',
  'roundRobin',
  'leastPing',
  'leastLoad',
]);
export type BalancerStrategyType = z.infer<typeof BalancerStrategyTypeSchema>;

export const BalancerCostObjectSchema = z.object({
  regexp: z.boolean().default(false),
  match: z.string(),
  value: z.number(),
});
export type BalancerCostObject = z.infer<typeof BalancerCostObjectSchema>;

export const BalancerStrategySettingsSchema = z.object({
  expected: z.number().int().min(0).optional(),
  maxRTT: z.string().optional(),
  tolerance: z.number().min(0).max(1).optional(),
  baselines: z.array(z.string()).optional(),
  costs: z.array(BalancerCostObjectSchema).optional(),
});
export type BalancerStrategySettings = z.infer<typeof BalancerStrategySettingsSchema>;

export const BalancerStrategySchema = z.object({
  type: BalancerStrategyTypeSchema.default('random'),
  settings: BalancerStrategySettingsSchema.optional(),
});
export type BalancerStrategy = z.infer<typeof BalancerStrategySchema>;

// The nodes a balancer sends traffic out through, and the client of the panel that logs in to them.
export const BalancerNodeMembersSchema = z.looseObject({
  client: z.string().optional(),
  nodeIds: z.array(z.number().int().positive()).optional(),
});
export type BalancerNodeMembers = z.infer<typeof BalancerNodeMembersSchema>;

export const BalancerObjectSchema = z
  .looseObject({
    tag: z.string().trim().min(1),
    selector: z.array(z.string()),
    fallbackTag: z.string().optional(),
    // Panel-only: the outbound for when fallbackTag does not answer either; the panel turns it into balancers.
    fallbackTag2: z.string().optional(),
    strategy: BalancerStrategySchema.optional(),
    nodeMembers: BalancerNodeMembersSchema.optional(),
  })
  .refine(
    (balancer) => balancer.selector.length > 0 || (balancer.nodeMembers?.nodeIds?.length ?? 0) > 0,
    { message: 'A balancer selects an outbound or a node', path: ['selector'] },
  );
export type BalancerObject = z.infer<typeof BalancerObjectSchema>;
