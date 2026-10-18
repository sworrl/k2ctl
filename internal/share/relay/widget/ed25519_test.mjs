// Ed25519 verifier test: `node ed25519_test.mjs`. Checks the pure-JS verifier
// (verifyJS) against RFC 8032's first vector and against signatures node's own
// crypto produces, plus the WebCrypto-first wrapper (verify).
import { generateKeyPairSync, sign, randomBytes } from 'node:crypto';
import assert from 'node:assert/strict';
import { verify, verifyJS } from './ed25519.js';

const hex = (s) => Uint8Array.from(Buffer.from(s, 'hex'));

// RFC 8032 section 7.1, test 1 (empty message).
const pub1 = hex('d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a');
const sig1 = hex('e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b');
assert.equal(await verifyJS(sig1, new Uint8Array(0), pub1), true, 'RFC 8032 vector 1');
assert.equal(await verifyJS(sig1, new Uint8Array([1]), pub1), false, 'vector 1 with a different message');

// RFC 8032 test 2 (one byte message 0x72).
const pub2 = hex('3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c');
const sig2 = hex('92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00');
assert.equal(await verifyJS(sig2, new Uint8Array([0x72]), pub2), true, 'RFC 8032 vector 2');

let rounds = 0;
for (let i = 0; i < 12; i++) {
  const kp = generateKeyPairSync('ed25519');
  const pub = Uint8Array.from(Buffer.from(kp.publicKey.export({ format: 'jwk' }).x, 'base64url'));
  const msg = randomBytes(i === 0 ? 0 : 1 + Math.floor(Math.random() * 3000));
  const sig = Uint8Array.from(sign(null, msg, kp.privateKey));
  assert.equal(await verifyJS(sig, msg, pub), true, `round ${i}: valid signature`);
  assert.equal(await verify(sig, msg, pub), true, `round ${i}: wrapper`);
  if (msg.length) {
    const bad = Uint8Array.from(msg); bad[Math.floor(Math.random() * bad.length)] ^= 0x01;
    assert.equal(await verifyJS(sig, bad, pub), false, `round ${i}: tampered message`);
  }
  const badSig = Uint8Array.from(sig); badSig[Math.floor(Math.random() * 64)] ^= 0x80;
  assert.equal(await verifyJS(badSig, msg, pub), false, `round ${i}: tampered signature`);
  const other = Uint8Array.from(Buffer.from(generateKeyPairSync('ed25519').publicKey.export({ format: 'jwk' }).x, 'base64url'));
  assert.equal(await verifyJS(sig, msg, other), false, `round ${i}: other key`);
  rounds++;
}
// Degenerate inputs.
assert.equal(await verifyJS(new Uint8Array(63), new Uint8Array(0), pub1), false, 'short signature');
assert.equal(await verifyJS(new Uint8Array(64), new Uint8Array(0), new Uint8Array(31)), false, 'short key');
assert.equal(await verifyJS(new Uint8Array(64).fill(0xff), new Uint8Array(0), pub1), false, 'S out of range');

// The large-message path the widget uses for path.bin (a few MB) stays quick.
const kp = generateKeyPairSync('ed25519');
const pub = Uint8Array.from(Buffer.from(kp.publicKey.export({ format: 'jwk' }).x, 'base64url'));
const big = randomBytes(2 << 20);
const sigBig = Uint8Array.from(sign(null, big, kp.privateKey));
const t0 = Date.now();
assert.equal(await verifyJS(sigBig, big, pub), true, '2 MB message');
console.log(`ok ed25519: RFC vectors, ${rounds} node round trips, 2 MB in ${Date.now() - t0} ms`);
