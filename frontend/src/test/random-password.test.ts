import { describe, expect, it } from 'vitest';

import { randomPassword } from '@/lib/random-password';

describe('randomPassword', () => {
  it('makes a password of the length asked, from characters that read and copy cleanly', () => {
    expect(randomPassword()).toHaveLength(20);
    expect(randomPassword(8)).toHaveLength(8);
    expect(randomPassword(64)).toMatch(
      /^[abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789]{64}$/,
    );
  });

  it('makes another one each time', () => {
    const seen = new Set(Array.from({ length: 50 }, () => randomPassword()));
    expect(seen.size).toBe(50);
  });
});
