package core

import (
	"errors"
	"iter"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// dictCacheKey identifies a cached dictionary.
type dictCacheKey struct {
	dbID   uintptr
	dictID int64
}

// cachedDict holds the raw bytes of a cached dictionary.
type cachedDict struct {
	dict      []byte
	createdAt time.Time
}

var (
	dictCache   sync.Map // map[dictCacheKey]*cachedDict
	dictCacheMu sync.Mutex
)

func init() {
	// Periodically clean expired cache entries.
	go func() {
		for range time.Tick(10 * time.Second) {
			dictCacheMu.Lock()
			dictCache.Range(func(key, value any) bool {
				cd := value.(*cachedDict)
				if time.Since(cd.createdAt) > 30*time.Second {
					dictCache.Delete(key)
				}
				return true
			})
			dictCacheMu.Unlock()
		}
	}()
}

// lookupDict returns the raw dictionary bytes for a given dictID.
// Returns nil if dictID <= 0 (no dictionary or [nodict]).
func lookupDict(db Conn, dictID int64) ([]byte, error) {
	if dictID <= 0 {
		return nil, nil
	}

	dbPtr := db.ConnPtr()
	key := dictCacheKey{dbID: dbPtr, dictID: dictID}

	if v, ok := dictCache.Load(key); ok {
		cd := v.(*cachedDict)
		return cd.dict, nil
	}

	// Load from _zstd_dicts table.
	stmt, err := db.Prepare(`SELECT dict FROM _zstd_dicts WHERE id = ?`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()

	stmt.BindInt64(1, dictID)
	ok, err := stmt.Step()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("zstd: dictionary not found")
	}

	dictBytes := stmt.ColumnBlob(0, nil)
	if err := stmt.Err(); err != nil {
		return nil, err
	}

	if len(dictBytes) == 0 {
		return nil, nil
	}

	dictCache.Store(key, &cachedDict{
		dict:      dictBytes,
		createdAt: time.Now(),
	})

	return dictBytes, nil
}

// registerDictFunctions registers dictionary-related SQL functions.
func registerDictFunctions(db Conn) error {
	if err := createZstdDictsTable(db); err != nil {
		return err
	}

	// zstd_train_dict_and_save(data, dict_size, sample_count, chooser_key)
	if err := db.CreateAggregateFunction("zstd_train_dict_and_save", 4,
		INNOCUOUS,
		func(ctx Context, seq iter.Seq[[]Value]) {
			var params struct {
				dictSize    int64
				sampleCount int64
				chooserKey  string
				ok          bool
			}

			// Reservoir sampling.
			var reservoir [][]byte
			totalCount := int64(0)

			for arg := range seq {
				if !params.ok {
					params.dictSize = arg[1].Int64()
					params.sampleCount = arg[2].Int64()
					params.chooserKey = arg[3].Text()
					params.ok = true
					if params.sampleCount > 0 {
						reservoir = make([][]byte, 0, params.sampleCount)
					}
				}

				if params.sampleCount <= 0 {
					continue
				}

				cur := arg[0].Blob(nil)
				if totalCount < params.sampleCount {
					reservoir = append(reservoir, append([]byte(nil), cur...))
				} else {
					j := rand.IntN(int(totalCount + 1))
					if j < int(params.sampleCount) {
						reservoir[j] = append([]byte(nil), cur...)
					}
				}
				totalCount++
			}

			if !params.ok || len(reservoir) == 0 || params.dictSize < 256 {
				ctx.ResultNull()
				return
			}

			// Train dictionary.
			// BuildDict requires a History of at least 8 bytes whose length must
			// cover the reference offsets found in the samples (typically around
			// the sample size). A history that is too short produces a dictionary
			// with invalid offsets, so concatenate samples until it is long enough.
			// Explicit Offsets are also required: with the default zero offsets,
			// highly repetitive samples make BuildDict derive an offset of 0,
			// producing a dictionary that fails to load.
			history := make([]byte, 0, 4096)
			for _, s := range reservoir {
				history = append(history, s...)
				if len(history) >= 4096 {
					break
				}
			}
			dictBytes, err := zstd.BuildDict(zstd.BuildDictOptions{
				ID:       1,
				Contents: reservoir,
				History:  history,
				Offsets:  [3]int{1, 4, 8},
				Level:    zstd.SpeedDefault,
			})
			if err != nil {
				// Not enough data to train — return NULL, caller will fall back.
				ctx.ResultNull()
				return
			}

			// Save to _zstd_dicts.
			conn := ctx.Conn()
			_ = createZstdDictsTable(conn)
			insStmt, insErr := conn.Prepare(
				`INSERT OR REPLACE INTO _zstd_dicts (chooser_key, dict) VALUES (?, ?)`,
			)
			if insErr != nil {
				ctx.ResultError(insErr)
				return
			}
			insStmt.BindText(1, params.chooserKey)
			insStmt.BindBlob(2, dictBytes)
			_, insErr = insStmt.Step()
			insStmt.Close()
			if insErr != nil {
				ctx.ResultError(insErr)
				return
			}
			if err := insStmt.Err(); err != nil {
				ctx.ResultError(err)
				return
			}

			// Get the new dict ID.
			idStmt, err := conn.Prepare(`SELECT id FROM _zstd_dicts WHERE chooser_key = ?`)
			if err != nil {
				ctx.ResultError(err)
				return
			}
			defer idStmt.Close()
			idStmt.BindText(1, params.chooserKey)
			ok, err := idStmt.Step()
			if err != nil {
				ctx.ResultError(err)
				return
			}
			if ok {
				ctx.ResultInt64(idStmt.ColumnInt64(0))
			} else {
				ctx.ResultNull()
			}
		}); err != nil {
		return err
	}

	return nil
}
