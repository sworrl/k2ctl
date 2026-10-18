package wire

import "crypto/cipher"

// chacha20poly1305Cipher is a thin name over cipher.AEAD so the call sites read as
// what they are; XChaCha20-Poly1305 is the only AEAD the feed will ever use.
type chacha20poly1305Cipher struct{ cipher.AEAD }
