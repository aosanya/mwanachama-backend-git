package mwanachamagit

import "encoding/binary"

const (
	bloomBitsPerObject   = 10
	bloomHashCount       = 7
	bloomInitialCapacity = 1024
	bloomBitsPerByte     = 8
	bloomHashWordBytes   = 8
)

type objectBloom struct {
	bits []byte
}

func newObjectBloom(capacity int64) *objectBloom {
	size := (capacity*bloomBitsPerObject + bloomBitsPerByte - 1) / bloomBitsPerByte
	return &objectBloom{bits: make([]byte, size)}
}

func objectBloomFromBytes(raw []byte) *objectBloom {
	return &objectBloom{bits: raw}
}

func (b *objectBloom) bitCount() uint64 {
	return uint64(len(b.bits)) * bloomBitsPerByte
}

func (b *objectBloom) capacity() int64 {
	return int64(b.bitCount()) / bloomBitsPerObject
}

func (b *objectBloom) positions(sha []byte) [bloomHashCount]uint64 {
	first := binary.BigEndian.Uint64(sha[:bloomHashWordBytes])
	step := binary.BigEndian.Uint64(sha[bloomHashWordBytes:2*bloomHashWordBytes]) | 1
	var out [bloomHashCount]uint64
	for i := range out {
		out[i] = (first + uint64(i)*step) % b.bitCount()
	}
	return out
}

func (b *objectBloom) add(sha []byte) {
	for _, position := range b.positions(sha) {
		b.bits[position/bloomBitsPerByte] |= 1 << (position % bloomBitsPerByte)
	}
}

func (b *objectBloom) maybe(sha []byte) bool {
	for _, position := range b.positions(sha) {
		if b.bits[position/bloomBitsPerByte]&(1<<(position%bloomBitsPerByte)) == 0 {
			return false
		}
	}
	return true
}
