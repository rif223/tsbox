/* SHA-1 / SHA-256 / SHA-384 / SHA-512 one-shot digests (FIPS 180-4), for crypto.subtle.digest. */
#ifndef TSBOX_SHA_H
#define TSBOX_SHA_H
#include <stddef.h>
#include <stdint.h>
void sha1(const uint8_t *p, size_t n, uint8_t out[20]);
void sha256(const uint8_t *p, size_t n, uint8_t out[32]);
void sha384(const uint8_t *p, size_t n, uint8_t out[48]);
void sha512(const uint8_t *p, size_t n, uint8_t out[64]);
#endif
