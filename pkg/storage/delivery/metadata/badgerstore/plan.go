package badgerstore

import (
	"context"
	"errors"
	"github.com/dgraph-io/badger"
	"github.com/google/uuid"
	"time"
)

func (s *LocalDeliveryQueueStore) CommitPlan(ctx context.Context, _ uint64, id uuid.UUID, body []byte, _ bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	marker := []byte("accepted/" + id.String())
	inserted := false
	err := s.sm.db.Update(func(tx *badger.Txn) error {
		if _, e := tx.Get(marker); !errors.Is(e, badger.ErrKeyNotFound) {
			return e
		}
		if err := tx.SetEntry(badger.NewEntry(marker, []byte{1}).WithTTL(s.receiptTTL)); err != nil {
			return err
		}
		inserted = true
		return tx.Set([]byte("pending/"+id.String()), body)
	})
	return inserted && err == nil, err
}
func (s *LocalDeliveryQueueStore) HasPlan(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	err := s.sm.db.View(func(tx *badger.Txn) error { _, err := tx.Get([]byte("accepted/" + id.String())); return err })
	if errors.Is(err, badger.ErrKeyNotFound) {
		return false, nil
	}
	return err == nil, err
}
func (s *LocalDeliveryQueueStore) FinishPlan(ctx context.Context, _ uint64, id uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.sm.db.Update(func(tx *badger.Txn) error { return tx.Delete([]byte("pending/" + id.String())) })
}
func (s *LocalDeliveryQueueStore) PendingPlans(ctx context.Context, _ uint64, visit func([]byte) error) error {
	return s.sm.db.View(func(tx *badger.Txn) error {
		it := tx.NewIterator(badger.DefaultIteratorOptions)
		defer it.Close()
		prefix := []byte("pending/")
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := it.Item().Value(visit); err != nil {
				return err
			}
		}
		return nil
	})
}
func (s *LocalDeliveryQueueStore) SetReceiptTTL(ttl time.Duration) {
	if ttl > 0 {
		s.receiptTTL = ttl
	}
}

func (s *LocalDeliveryQueueStore) CheckpointPlan(ctx context.Context, _ uint64, id uuid.UUID, b []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := []byte("pending/" + id.String())
	return s.sm.db.Update(func(tx *badger.Txn) error {
		if _, err := tx.Get(key); err != nil {
			return err
		}
		return tx.Set(key, b)
	})
}
func (s *LocalDeliveryQueueStore) PendingPlan(ctx context.Context, _ uint64, id uuid.UUID) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var b []byte
	err := s.sm.db.View(func(tx *badger.Txn) error {
		item, err := tx.Get([]byte("pending/" + id.String()))
		if errors.Is(err, badger.ErrKeyNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		b, err = item.ValueCopy(nil)
		return err
	})
	return b, err
}
