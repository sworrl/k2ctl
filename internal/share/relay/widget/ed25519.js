/**
 * @license
 * Ed25519 signature verification (RFC 8032) in plain JavaScript with BigInt, used
 * when the browser's WebCrypto has no Ed25519. Verification only: the widget never
 * signs. SHA-512 comes from WebCrypto (every browser has that).
 *
 * MIT License. Copyright (c) 2026 sworrl.
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions: the above copyright notice and this
 * permission notice shall be included in all copies or substantial portions of the
 * Software. THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND.
 */

const P = (1n << 255n) - 19n;
const L = (1n << 252n) + 27742317777372353535851937790883648493n;

function mod(a, m = P) { const r = a % m; return r >= 0n ? r : r + m; }
function pow(b, e, m = P) {
  let r = 1n;
  b = mod(b, m);
  while (e > 0n) { if (e & 1n) r = (r * b) % m; b = (b * b) % m; e >>= 1n; }
  return r;
}
const D = mod(-121665n * pow(121666n, P - 2n));
const SQRT_M1 = pow(2n, (P - 1n) / 4n);

// Points are extended twisted Edwards coordinates [X, Y, Z, T]; the unified
// addition (add-2008-hwcd-3, a = -1) also doubles, so there is one formula.
const ZERO = [0n, 1n, 1n, 0n];
function add(p, q) {
  const A = mod((p[1] - p[0]) * (q[1] - q[0]));
  const B = mod((p[1] + p[0]) * (q[1] + q[0]));
  const C = mod(p[3] * 2n * D * q[3]);
  const Dd = mod(p[2] * 2n * q[2]);
  const E = B - A, F = Dd - C, G = Dd + C, H = B + A;
  return [mod(E * F), mod(G * H), mod(F * G), mod(E * H)];
}
function mul(p, n) {
  let r = ZERO, a = p;
  while (n > 0n) { if (n & 1n) r = add(r, a); a = add(a, a); n >>= 1n; }
  return r;
}
function equal(p, q) {
  return mod(p[0] * q[2]) === mod(q[0] * p[2]) && mod(p[1] * q[2]) === mod(q[1] * p[2]);
}
function little(b) { let r = 0n; for (let i = b.length - 1; i >= 0; i--) r = (r << 8n) | BigInt(b[i]); return r; }

/** decompress reads a 32-byte point; null when it is not on the curve. */
function decompress(b) {
  if (b.length !== 32) return null;
  const sign = b[31] >> 7;
  const y = little(b) & ((1n << 255n) - 1n);
  if (y >= P) return null;
  const y2 = mod(y * y);
  const u = mod(y2 - 1n), v = mod(D * y2 + 1n);
  const v3 = mod(v * v * v), v7 = mod(v3 * v3 * v);
  let x = mod(u * v3 * pow(mod(u * v7), (P - 5n) / 8n));
  const vx2 = mod(v * x * x);
  if (vx2 === mod(-u)) x = mod(x * SQRT_M1);
  else if (vx2 !== u) return null;
  if (x === 0n && sign) return null;
  if (Number(x & 1n) !== sign) x = P - x;
  return [x, y, 1n, mod(x * y)];
}

const BASE = decompress(Uint8Array.from([0x58, ...new Array(31).fill(0x66)]));

/**
 * verifyJS checks sig (64 bytes) over msg with the 32-byte public key pub, the
 * cofactorless way (like Go's crypto/ed25519). Async only for SHA-512.
 */
export async function verifyJS(sig, msg, pub) {
  if (sig.length !== 64 || pub.length !== 32) return false;
  const A = decompress(pub), R = decompress(sig.subarray(0, 32));
  if (!A || !R) return false;
  const S = little(sig.subarray(32));
  if (S >= L) return false;
  const h = new Uint8Array(64 + msg.length);
  h.set(sig.subarray(0, 32), 0);
  h.set(pub, 32);
  h.set(msg, 64);
  const k = mod(little(new Uint8Array(await crypto.subtle.digest('SHA-512', h))), L);
  return equal(mul(BASE, S), add(R, mul(A, k)));
}

/**
 * verify uses WebCrypto's Ed25519 when the browser has it and verifyJS otherwise.
 * It throws when there is no crypto.subtle at all (a plain-http page), so the
 * caller can tell "cannot verify here" from "forged".
 */
export async function verify(sig, msg, pub) {
  if (!globalThis.crypto || !crypto.subtle) throw new Error('no WebCrypto');
  try {
    const key = await crypto.subtle.importKey('raw', pub, { name: 'Ed25519' }, false, ['verify']);
    return await crypto.subtle.verify({ name: 'Ed25519' }, key, sig, msg);
  } catch (e) {
    return verifyJS(sig, msg, pub);
  }
}
