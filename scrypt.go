package main

// scrypt（N=16384, r=8, p=1）的纯标准库实现。
// 之所以自己写：Go 模块代理不可用，且必须与 Node 的 crypto.scryptSync 逐字节一致，
// 才能直接复用已有的 data/auth.json（salt + 64 字节 hash）。

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
)

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var buf [4]byte
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)
	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(buf[:], uint32(block))
		prf.Write(buf[:])
		u = prf.Sum(u[:0])
		t := make([]byte, hashLen)
		copy(t, u)
		for n := 2; n <= iter; n++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for i := range t {
				t[i] ^= u[i]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func rotl32(x uint32, n uint) uint32 { return x<<n | x>>(32-n) }

// salsa208 是 Salsa20/8 core（8 轮），scrypt 用它做混淆。
func salsa208(out *[64]byte, in *[64]byte) {
	var x [16]uint32
	for i := 0; i < 16; i++ {
		x[i] = binary.LittleEndian.Uint32(in[i*4:])
	}
	z := x
	for i := 0; i < 8; i += 2 {
		z[4] ^= rotl32(z[0]+z[12], 7)
		z[8] ^= rotl32(z[4]+z[0], 9)
		z[12] ^= rotl32(z[8]+z[4], 13)
		z[0] ^= rotl32(z[12]+z[8], 18)
		z[9] ^= rotl32(z[5]+z[1], 7)
		z[13] ^= rotl32(z[9]+z[5], 9)
		z[1] ^= rotl32(z[13]+z[9], 13)
		z[5] ^= rotl32(z[1]+z[13], 18)
		z[14] ^= rotl32(z[10]+z[6], 7)
		z[2] ^= rotl32(z[14]+z[10], 9)
		z[6] ^= rotl32(z[2]+z[14], 13)
		z[10] ^= rotl32(z[6]+z[2], 18)
		z[3] ^= rotl32(z[15]+z[11], 7)
		z[7] ^= rotl32(z[3]+z[15], 9)
		z[11] ^= rotl32(z[7]+z[3], 13)
		z[15] ^= rotl32(z[11]+z[7], 18)
		z[1] ^= rotl32(z[0]+z[3], 7)
		z[2] ^= rotl32(z[1]+z[0], 9)
		z[3] ^= rotl32(z[2]+z[1], 13)
		z[0] ^= rotl32(z[3]+z[2], 18)
		z[6] ^= rotl32(z[5]+z[4], 7)
		z[7] ^= rotl32(z[6]+z[5], 9)
		z[4] ^= rotl32(z[7]+z[6], 13)
		z[5] ^= rotl32(z[4]+z[7], 18)
		z[11] ^= rotl32(z[10]+z[9], 7)
		z[8] ^= rotl32(z[11]+z[10], 9)
		z[9] ^= rotl32(z[8]+z[11], 13)
		z[10] ^= rotl32(z[9]+z[8], 18)
		z[12] ^= rotl32(z[15]+z[14], 7)
		z[13] ^= rotl32(z[12]+z[15], 9)
		z[14] ^= rotl32(z[13]+z[12], 13)
		z[15] ^= rotl32(z[14]+z[13], 18)
	}
	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:], x[i]+z[i])
	}
}

func blockMix(b, y []byte, r int) {
	var x [64]byte
	copy(x[:], b[(2*r-1)*64:])
	for i := 0; i < 2*r; i++ {
		for j := 0; j < 64; j++ {
			x[j] ^= b[i*64+j]
		}
		salsa208(&x, &x)
		copy(y[i*64:], x[:])
	}
	// 偶数块在前，奇数块在后（注意 copy 只认「较短的那个长度」，必须显式给两端上界）
	tmp := make([]byte, len(y))
	copy(tmp, y)
	for i := 0; i < r; i++ {
		copy(b[i*64:(i+1)*64], tmp[(2*i)*64:(2*i+1)*64])
		copy(b[(i+r)*64:(i+r+1)*64], tmp[(2*i+1)*64:(2*i+2)*64])
	}
}

func romix(b []byte, n, r int) {
	x := make([]byte, len(b))
	copy(x, b)
	v := make([]byte, n*len(b))
	y := make([]byte, len(b))
	for i := 0; i < n; i++ {
		copy(v[i*len(b):], x)
		blockMix(x, y, r)
	}
	for i := 0; i < n; i++ {
		j := int(binary.LittleEndian.Uint64(x[(2*r-1)*64:]) & uint64(n-1))
		src := v[j*len(b) : (j+1)*len(b)]
		for k := range x {
			x[k] ^= src[k]
		}
		blockMix(x, y, r)
	}
	copy(b, x)
}

// scryptKey 等价于 Node 的 crypto.scryptSync(pass, salt, keyLen)。
func scryptKey(password, salt []byte, n, r, p, keyLen int) []byte {
	b := pbkdf2SHA256(password, salt, 1, p*128*r)
	for i := 0; i < p; i++ {
		romix(b[i*128*r:(i+1)*128*r], n, r)
	}
	return pbkdf2SHA256(password, b, 1, keyLen)
}

// hashPass 与 server.js 的 hashPass 完全一致（scrypt 默认参数，64 字节，hex）。
func hashPass(pass, salt string) string {
	return hexEncode(scryptKey([]byte(pass), []byte(salt), 16384, 8, 1, 64))
}
