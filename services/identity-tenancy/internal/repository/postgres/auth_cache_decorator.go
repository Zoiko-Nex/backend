package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"zoikonex/identity-tenancy/internal/domain/authorization"
)

type cacheEntry struct {
	value     any
	expiresAt time.Time
}

type accessPolicyCacheDecorator struct {
	postgresStore authorization.AccessPolicyRepository
	redisClient   *redis.Client
	l1Cache       sync.Map
	l1TTL         time.Duration
	l2TTL         time.Duration
}

func NewAccessPolicyCacheDecorator(
	postgresStore authorization.AccessPolicyRepository,
	redisClient *redis.Client,
) authorization.AccessPolicyRepository {
	return &accessPolicyCacheDecorator{
		postgresStore: postgresStore,
		redisClient:   redisClient,
		l1TTL:         1 * time.Minute,
		l2TTL:         1 * time.Hour,
	}
}

func (d *accessPolicyCacheDecorator) Lock(ctx context.Context, tenantID, subjectType, subjectID string) error {
	return d.postgresStore.Lock(ctx, tenantID, subjectType, subjectID)
}

func (d *accessPolicyCacheDecorator) Create(ctx context.Context, policy *authorization.AccessPolicy) error {
	err := d.postgresStore.Create(ctx, policy)
	if err != nil {
		return err
	}
	d.evict(ctx, policy)
	return nil
}

func (d *accessPolicyCacheDecorator) Update(ctx context.Context, policy *authorization.AccessPolicy) error {
	err := d.postgresStore.Update(ctx, policy)
	if err != nil {
		return err
	}
	d.evict(ctx, policy)
	return nil
}

func (d *accessPolicyCacheDecorator) GetByID(ctx context.Context, id string) (*authorization.AccessPolicy, error) {
	idKey := fmt.Sprintf("auth:policy:id:%s", id)

	// 1. Try L1 Cache (Go Local Memory)
	if entry, ok := d.l1Cache.Load(idKey); ok {
		e := entry.(cacheEntry)
		if time.Now().Before(e.expiresAt) {
			return e.value.(*authorization.AccessPolicy), nil
		}
		d.l1Cache.Delete(idKey)
	}

	// 2. Try L2 Cache (Redis)
	val, err := d.redisClient.Get(ctx, idKey).Result()
	if err == nil {
		var policy authorization.AccessPolicy
		if json.Unmarshal([]byte(val), &policy) == nil {
			// Populate L1
			d.l1Cache.Store(idKey, cacheEntry{
				value:     &policy,
				expiresAt: time.Now().Add(d.l1TTL),
			})
			return &policy, nil
		}
	}

	// 3. Fallback to Postgres Store
	policy, err := d.postgresStore.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, nil
	}

	// Populate L1 & L2
	d.l1Cache.Store(idKey, cacheEntry{
		value:     policy,
		expiresAt: time.Now().Add(d.l1TTL),
	})
	if payload, marshalErr := json.Marshal(policy); marshalErr == nil {
		_ = d.redisClient.Set(ctx, idKey, payload, d.l2TTL).Err()
	}

	return policy, nil
}

func (d *accessPolicyCacheDecorator) GetBySubject(ctx context.Context, tenantID, subjectType, subjectID string) ([]authorization.AccessPolicy, error) {
	subjKey := fmt.Sprintf("auth:policy:subject:%s:%s:%s", tenantID, subjectType, subjectID)

	// 1. Try L1 Cache (Go Local Memory)
	if entry, ok := d.l1Cache.Load(subjKey); ok {
		e := entry.(cacheEntry)
		if time.Now().Before(e.expiresAt) {
			return e.value.([]authorization.AccessPolicy), nil
		}
		d.l1Cache.Delete(subjKey)
	}

	// 2. Try L2 Cache (Redis)
	val, err := d.redisClient.Get(ctx, subjKey).Result()
	if err == nil {
		var policies []authorization.AccessPolicy
		if json.Unmarshal([]byte(val), &policies) == nil {
			// Populate L1
			d.l1Cache.Store(subjKey, cacheEntry{
				value:     policies,
				expiresAt: time.Now().Add(d.l1TTL),
			})
			return policies, nil
		}
	}

	// 3. Fallback to Postgres Store
	policies, err := d.postgresStore.GetBySubject(ctx, tenantID, subjectType, subjectID)
	if err != nil {
		return nil, err
	}

	// Populate L1 & L2
	d.l1Cache.Store(subjKey, cacheEntry{
		value:     policies,
		expiresAt: time.Now().Add(d.l1TTL),
	})
	if payload, marshalErr := json.Marshal(policies); marshalErr == nil {
		_ = d.redisClient.Set(ctx, subjKey, payload, d.l2TTL).Err()
	}

	return policies, nil
}

func (d *accessPolicyCacheDecorator) evict(ctx context.Context, policy *authorization.AccessPolicy) {
	idKey := fmt.Sprintf("auth:policy:id:%s", policy.ID)
	subjKey := fmt.Sprintf("auth:policy:subject:%s:%s:%s", policy.TenantID, policy.SubjectType, policy.SubjectID)

	// Evict L1 (local memory)
	d.l1Cache.Delete(idKey)
	d.l1Cache.Delete(subjKey)

	// Evict L2 (Redis)
	_ = d.redisClient.Del(ctx, idKey, subjKey).Err()
}
