// Package sign 实现抖音 Web 接口所需的本地签名：a_bogus、x-secsdk-web-signature 与 msToken。
//
// 算法移植自 Douyin_TikTok_Download_API（Apache-2.0，src/dtk/signing/native），
// 版权与许可说明见仓库根目录 NOTICE。签名只依赖标准库，结果与上游 Python 实现逐字节一致，
// 由 sign_test.go 中的固定随机序列向量保证。
package sign

import "encoding/binary"

// sm3IV 是 GB/T 32905-2016 规定的初始向量。
var sm3IV = [8]uint32{0x7380166F, 0x4914B2B9, 0x172442D7, 0xDA8A0600, 0xA96F30BC, 0x163138AA, 0xE38DEE4D, 0xB0FB0E4E}

const (
	sm3T0 = 0x79CC4519
	sm3T1 = 0x7A879D8A
)

func rotl(x uint32, n uint) uint32 {
	n %= 32
	return x<<n | x>>(32-n)
}

// sm3Compress 处理一个 64 字节分组；a_bogus 只需要摘要结果，不需要流式接口。
func sm3Compress(state [8]uint32, block []byte) [8]uint32 {
	var w [68]uint32
	var w1 [64]uint32
	for i := 0; i < 16; i++ {
		w[i] = binary.BigEndian.Uint32(block[i*4:])
	}
	for j := 16; j < 68; j++ {
		x := w[j-16] ^ w[j-9] ^ rotl(w[j-3], 15)
		w[j] = x ^ rotl(x, 15) ^ rotl(x, 23) ^ rotl(w[j-13], 7) ^ w[j-6]
	}
	for j := 0; j < 64; j++ {
		w1[j] = w[j] ^ w[j+4]
	}
	a, b, c, d, e, f, g, h := state[0], state[1], state[2], state[3], state[4], state[5], state[6], state[7]
	for j := 0; j < 64; j++ {
		t := uint32(sm3T0)
		if j >= 16 {
			t = sm3T1
		}
		ss1 := rotl(rotl(a, 12)+e+rotl(t, uint(j)), 7)
		ss2 := ss1 ^ rotl(a, 12)
		var ff, gg uint32
		if j < 16 {
			ff, gg = a^b^c, e^f^g
		} else {
			ff, gg = (a&b)|(a&c)|(b&c), (e&f)|(^e&g)
		}
		tt1 := ff + d + ss2 + w1[j]
		tt2 := gg + h + ss1 + w[j]
		d, c, b, a = c, rotl(b, 9), a, tt1
		h, g, f, e = g, rotl(f, 19), e, tt2^rotl(tt2, 9)^rotl(tt2, 17)
	}
	return [8]uint32{state[0] ^ a, state[1] ^ b, state[2] ^ c, state[3] ^ d, state[4] ^ e, state[5] ^ f, state[6] ^ g, state[7] ^ h}
}

// SM3 返回 32 字节摘要。
func SM3(message []byte) []byte {
	bitLength := uint64(len(message)) * 8
	padded := append(append([]byte{}, message...), 0x80)
	for len(padded)%64 != 56 {
		padded = append(padded, 0)
	}
	padded = binary.BigEndian.AppendUint64(padded, bitLength)
	state := sm3IV
	for offset := 0; offset < len(padded); offset += 64 {
		state = sm3Compress(state, padded[offset:offset+64])
	}
	out := make([]byte, 0, 32)
	for _, word := range state {
		out = binary.BigEndian.AppendUint32(out, word)
	}
	return out
}
