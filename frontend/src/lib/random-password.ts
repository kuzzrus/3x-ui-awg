// The characters a generated password draws on: none that reads ambiguously or copies badly, like the one the panel mints
// for its own AdGuard Home.
const ALPHABET = 'abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789';

// A password of the given length with every character drawn evenly: a byte that would favour the first letters is dropped.
export function randomPassword(length = 20): string {
  const limit = 256 - (256 % ALPHABET.length);
  let out = '';
  while (out.length < length) {
    for (const byte of crypto.getRandomValues(new Uint8Array(length))) {
      if (byte < limit && out.length < length) out += ALPHABET[byte % ALPHABET.length];
    }
  }
  return out;
}
