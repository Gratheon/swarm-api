package graph

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadLastInspections(t *testing.T, loader *LastInspectionLoader, hiveIDs []string) ([]*string, []error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	results := make([]*string, len(hiveIDs))
	errs := make([]error, len(hiveIDs))
	var wg sync.WaitGroup
	for i, hiveID := range hiveIDs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = loader.Load(ctx, hiveID, "1")
		}()
	}
	wg.Wait()
	return results, errs
}

func TestLastInspectionLoader(t *testing.T) {
	t.Parallel()

	t.Run("uses one query for many hives, including repeated ones", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		var calls atomic.Int32
		loader := NewLastInspectionLoader(nil)
		loader.wait = 100 * time.Millisecond
		loader.fetch = func(hiveIDs []string, userID string) (map[string]string, error) {
			calls.Add(1)
			assert.ElementsMatch(t, []string{"10", "20", "30"}, hiveIDs)
			assert.Equal(t, "1", userID)
			return map[string]string{"10": "2026-01-01 00:00:00", "20": "2026-02-02 00:00:00"}, nil
		}

		// ACT
		results, errs := loadLastInspections(t, loader, []string{"10", "20", "30", "10"})

		// ASSERT
		for _, err := range errs {
			require.NoError(t, err)
		}
		assert.Equal(t, int32(1), calls.Load())
		assert.Equal(t, "2026-01-01 00:00:00", *results[0])
		assert.Equal(t, "2026-02-02 00:00:00", *results[1])
		assert.Nil(t, results[2])
		assert.Equal(t, "2026-01-01 00:00:00", *results[3])
	})

	t.Run("returns the query error to every caller", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		dbErr := errors.New("db is down")
		loader := NewLastInspectionLoader(nil)
		loader.fetch = func([]string, string) (map[string]string, error) { return nil, dbErr }

		// ACT
		_, errs := loadLastInspections(t, loader, []string{"10", "20"})

		// ASSERT
		for _, err := range errs {
			assert.ErrorIs(t, err, dbErr)
		}
	})
}
