package core

import (
	"bytes"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// zstd magic bytes: 0x28 0xB5 0x2F 0xFD
var zstdMagic = []byte{0x28, 0xB5, 0x2F, 0xFD}

// Encoder level mapping: 1=Fastest, 2=Default, 3=Better, 4=Best
func encoderLevel(level int) zstd.EncoderLevel {
	switch level {
	case 1:
		return zstd.SpeedFastest
	case 3:
		return zstd.SpeedBetterCompression
	case 4:
		return zstd.SpeedBestCompression
	default:
		return zstd.SpeedDefault
	}
}

var (
	defaultEncoderPool = sync.Pool{
		New: func() any {
			enc, _ := zstd.NewWriter(nil,
				zstd.WithEncoderCRC(false),
				zstd.WithEncoderLevel(zstd.SpeedDefault),
				zstd.WithSingleSegment(true),
			)
			return enc
		},
	}
	defaultDecoderPool = sync.Pool{
		New: func() any {
			dec, _ := zstd.NewReader(nil)
			return dec
		},
	}
)

// stripMagic removes the zstd magic bytes from compressed data for compact mode.
func stripMagic(data []byte) []byte {
	if len(data) >= 4 && bytes.Equal(data[:4], zstdMagic) {
		return data[4:]
	}
	return data
}

// restoreMagic prepends zstd magic bytes if missing (for compact mode decompression).
func restoreMagic(data []byte) []byte {
	if len(data) >= 4 && bytes.Equal(data[:4], zstdMagic) {
		return data
	}
	full := make([]byte, 4+len(data))
	copy(full, zstdMagic)
	copy(full[4:], data)
	return full
}

// returnRaw returns the raw data as-is (fallback when decompression fails).
func returnRaw(ctx Context, data []byte, isText bool) {
	if isText {
		ctx.ResultText(string(data))
	} else {
		ctx.ResultBlob(data)
	}
}

// registerCompressFunctions registers the core compress/decompress SQL functions.
func registerCompressFunctions(db Conn) error {
	// zstd_compress(data, level, dict, compact)
	if err := db.CreateFunction("zstd_compress", 4, INNOCUOUS,
		func(ctx Context, args []Value) {
			if args[0].Type() == NULL {
				ctx.ResultNull()
				return
			}
			data := args[0].Blob(nil)
			level := optionalInt(args, 1, 3)
			dictID := optionalInt64(args, 2, 0)
			compact := optionalBool(args, 3, true)

			var enc *zstd.Encoder
			if dictID > 0 {
				dictBytes, err := lookupDict(ctx.Conn(), dictID)
				if err != nil || dictBytes == nil {
					if err != nil {
						ctx.ResultError(err)
					} else {
						ctx.ResultNull()
					}
					return
				}
				enc, err = zstd.NewWriter(nil,
					zstd.WithEncoderDict(dictBytes),
					zstd.WithEncoderLevel(encoderLevel(level)),
					zstd.WithEncoderCRC(!compact),
					zstd.WithSingleSegment(true),
				)
				if err != nil {
					ctx.ResultError(err)
					return
				}
				defer enc.Close()
			} else {
				enc = defaultEncoderPool.Get().(*zstd.Encoder)
				defer defaultEncoderPool.Put(enc)
			}

			result := enc.EncodeAll(data, nil)
			if compact {
				result = stripMagic(result)
			}
			ctx.ResultBlob(result)
		}); err != nil {
		return err
	}

	// zstd_decompress(data, is_text, dict, compact)
	if err := db.CreateFunction("zstd_decompress", 4, INNOCUOUS,
		func(ctx Context, args []Value) {
			if args[0].Type() == NULL {
				ctx.ResultNull()
				return
			}
			data := args[0].Blob(nil)
			isText := optionalBool(args, 1, false)
			dictID := optionalInt64(args, 2, 0)
			compact := optionalBool(args, 3, true)

			// Restore magic bytes if compact mode.
			if compact {
				data = restoreMagic(data)
			}

			var dec *zstd.Decoder
			if dictID > 0 {
				dictBytes, err := lookupDict(ctx.Conn(), dictID)
				if err != nil || dictBytes == nil {
					if err != nil {
						ctx.ResultError(err)
					} else {
						ctx.ResultNull()
					}
					return
				}
				dec, err = zstd.NewReader(nil, zstd.WithDecoderDicts(dictBytes))
				if err != nil {
					ctx.ResultError(err)
					return
				}
				defer dec.Close()
			} else {
				dec = defaultDecoderPool.Get().(*zstd.Decoder)
				defer defaultDecoderPool.Put(dec)
			}

			result, err := dec.DecodeAll(data, nil)
			if err != nil {
				ctx.ResultError(err)
				return
			}
			if isText {
				ctx.ResultText(string(result))
			} else {
				ctx.ResultBlob(result)
			}
		}); err != nil {
		return err
	}

	// zstd_compress_col(data, level, dict, compact) — NULL-safe variant
	if err := db.CreateFunction("zstd_compress_col", 4, INNOCUOUS,
		func(ctx Context, args []Value) {
			if args[0].Type() == NULL {
				ctx.ResultNull()
				return
			}
			data := args[0].Blob(nil)
			if len(data) == 0 {
				ctx.ResultNull()
				return
			}
			level := optionalInt(args, 1, 3)
			dictID := optionalInt64(args, 2, 0)
			compact := optionalBool(args, 3, true)

			var enc *zstd.Encoder
			if dictID > 0 {
				dictBytes, err := lookupDict(ctx.Conn(), dictID)
				if err != nil || dictBytes == nil {
					if err != nil {
						ctx.ResultError(err)
					} else {
						ctx.ResultNull()
					}
					return
				}
				enc, err = zstd.NewWriter(nil,
					zstd.WithEncoderDict(dictBytes),
					zstd.WithEncoderLevel(encoderLevel(level)),
					zstd.WithEncoderCRC(false),
					zstd.WithSingleSegment(true),
				)
				if err != nil {
					ctx.ResultError(err)
					return
				}
				defer enc.Close()
			} else {
				enc = defaultEncoderPool.Get().(*zstd.Encoder)
				defer defaultEncoderPool.Put(enc)
			}

			result := enc.EncodeAll(data, nil)
			if compact {
				result = stripMagic(result)
			}
			ctx.ResultBlob(result)
		}); err != nil {
		return err
	}

	// zstd_decompress_col(data, is_text, dict, compact) — NULL-safe variant
	// Falls back to returning raw data when decompression fails (uncompressed rows).
	if err := db.CreateFunction("zstd_decompress_col", 4, INNOCUOUS,
		func(ctx Context, args []Value) {
			if args[0].Type() == NULL {
				ctx.ResultNull()
				return
			}
			data := args[0].Blob(nil)
			if len(data) == 0 {
				ctx.ResultNull()
				return
			}
			isText := optionalBool(args, 1, false)
			dictID := optionalInt64(args, 2, 0)
			compact := optionalBool(args, 3, true)

			// If dict is NULL (0), data is raw/uncompressed — return as-is.
			if dictID == 0 {
				returnRaw(ctx, data, isText)
				return
			}

			// Restore magic bytes if compact mode (data is known to be compressed).
			if compact {
				data = restoreMagic(data)
			}

			var dec *zstd.Decoder
			if dictID > 0 {
				dictBytes, err := lookupDict(ctx.Conn(), dictID)
				if err != nil || dictBytes == nil {
					// No dict available — return raw data (uncompressed).
					returnRaw(ctx, data, isText)
					return
				}
				dec, err = zstd.NewReader(nil, zstd.WithDecoderDicts(dictBytes))
				if err != nil {
					returnRaw(ctx, data, isText)
					return
				}
				defer dec.Close()
			} else {
				dec = defaultDecoderPool.Get().(*zstd.Decoder)
				defer defaultDecoderPool.Put(dec)
			}

			result, err := dec.DecodeAll(data, nil)
			if err != nil {
				// Decompression failed — data is likely uncompressed.
				returnRaw(ctx, data, isText)
				return
			}
			if isText {
				ctx.ResultText(string(result))
			} else {
				ctx.ResultBlob(result)
			}
		}); err != nil {
		return err
	}

	return nil
}
