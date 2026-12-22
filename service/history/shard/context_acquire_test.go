package shard

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/mocks"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/resource"
)

func TestAcquireShard(t *testing.T) {
	const shardID = 10
	// the previous owner persisted ackLevelAfterRead after the new owner read the shard and before it fenced the shard
	ackLevelRead := time.Unix(1000, 0)
	ackLevelAfterRead := time.Unix(1060, 0)

	shardInfoWith := func(rangeID int64, owner string, stolenSinceRenew int, timerAckLevel time.Time) *persistence.ShardInfo {
		return &persistence.ShardInfo{
			ShardID:          shardID,
			RangeID:          rangeID,
			Owner:            owner,
			StolenSinceRenew: stolenSinceRenew,
			TimerAckLevel:    timerAckLevel,
		}
	}

	tests := map[string]struct {
		setupMocks func(t *testing.T, shardMgr *mocks.ShardManager, hostIdentity string)
		// expectations on the acquired shard context, checked when wantErr is nil
		wantRangeID          int64
		wantStolenSinceRenew int
		wantTimerAckLevel    time.Time
		wantOwnerChanged     bool
		wantErr              error
	}{
		"uses the shard info read after the fence": {
			setupMocks: func(t *testing.T, shardMgr *mocks.ShardManager, hostIdentity string) {
				shardMgr.On("GetShard", mock.Anything, &persistence.GetShardRequest{ShardID: shardID}).
					Return(&persistence.GetShardResponse{ShardInfo: shardInfoWith(5, "previous-owner", 2, ackLevelRead)}, nil).Once()
				shardMgr.On("AcquireShard", mock.Anything, &persistence.AcquireShardRequest{ShardID: shardID, PreviousRangeID: 5}).
					Return(&persistence.AcquireShardResponse{ShardInfo: shardInfoWith(6, "previous-owner", 2, ackLevelAfterRead)}, nil).Once()
				shardMgr.On("UpdateShard", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateShardRequest) bool {
					return req.PreviousRangeID == 6 &&
						req.ShardInfo.RangeID == 6 &&
						req.ShardInfo.Owner == hostIdentity &&
						req.ShardInfo.StolenSinceRenew == 3 &&
						req.ShardInfo.TimerAckLevel.Equal(ackLevelAfterRead)
				})).Return(nil).Once()
			},
			wantRangeID:          6,
			wantStolenSinceRenew: 3,
			wantTimerAckLevel:    ackLevelAfterRead,
			wantOwnerChanged:     true,
		},
		"same owner acquires the shard again": {
			setupMocks: func(t *testing.T, shardMgr *mocks.ShardManager, hostIdentity string) {
				shardMgr.On("GetShard", mock.Anything, &persistence.GetShardRequest{ShardID: shardID}).
					Return(&persistence.GetShardResponse{ShardInfo: shardInfoWith(5, hostIdentity, 0, ackLevelRead)}, nil).Once()
				shardMgr.On("AcquireShard", mock.Anything, &persistence.AcquireShardRequest{ShardID: shardID, PreviousRangeID: 5}).
					Return(&persistence.AcquireShardResponse{ShardInfo: shardInfoWith(6, hostIdentity, 0, ackLevelRead)}, nil).Once()
				shardMgr.On("UpdateShard", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateShardRequest) bool {
					return req.PreviousRangeID == 6 && req.ShardInfo.StolenSinceRenew == 1
				})).Return(nil).Once()
			},
			wantRangeID:          6,
			wantStolenSinceRenew: 1,
			wantTimerAckLevel:    ackLevelRead,
			wantOwnerChanged:     false,
		},
		"shard does not exist": {
			setupMocks: func(t *testing.T, shardMgr *mocks.ShardManager, hostIdentity string) {
				shardMgr.On("GetShard", mock.Anything, &persistence.GetShardRequest{ShardID: shardID}).
					Return(nil, &types.EntityNotExistsError{}).Once()
				shardMgr.On("CreateShard", mock.Anything, mock.Anything).Return(nil).Once()
				shardMgr.On("AcquireShard", mock.Anything, &persistence.AcquireShardRequest{ShardID: shardID, PreviousRangeID: 0}).
					Return(&persistence.AcquireShardResponse{ShardInfo: shardInfoWith(1, "", 0, time.Time{})}, nil).Once()
				shardMgr.On("UpdateShard", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateShardRequest) bool {
					return req.PreviousRangeID == 1 && req.ShardInfo.Owner == hostIdentity
				})).Return(nil).Once()
			},
			wantRangeID:          1,
			wantStolenSinceRenew: 1,
			wantTimerAckLevel:    time.Time{},
			wantOwnerChanged:     true,
		},
		"another host acquires the shard first": {
			setupMocks: func(t *testing.T, shardMgr *mocks.ShardManager, hostIdentity string) {
				shardMgr.On("GetShard", mock.Anything, &persistence.GetShardRequest{ShardID: shardID}).
					Return(&persistence.GetShardResponse{ShardInfo: shardInfoWith(5, "previous-owner", 0, ackLevelRead)}, nil).Once()
				shardMgr.On("AcquireShard", mock.Anything, &persistence.AcquireShardRequest{ShardID: shardID, PreviousRangeID: 5}).
					Return(nil, &persistence.ShardOwnershipLostError{ShardID: shardID, Msg: "lost"}).Once()
			},
			wantErr: &persistence.ShardOwnershipLostError{ShardID: shardID, Msg: "lost"},
		},
		"persisting the owner after the fence fails": {
			setupMocks: func(t *testing.T, shardMgr *mocks.ShardManager, hostIdentity string) {
				shardMgr.On("GetShard", mock.Anything, &persistence.GetShardRequest{ShardID: shardID}).
					Return(&persistence.GetShardResponse{ShardInfo: shardInfoWith(5, "previous-owner", 0, ackLevelRead)}, nil).Once()
				shardMgr.On("AcquireShard", mock.Anything, &persistence.AcquireShardRequest{ShardID: shardID, PreviousRangeID: 5}).
					Return(&persistence.AcquireShardResponse{ShardInfo: shardInfoWith(6, "previous-owner", 0, ackLevelRead)}, nil).Once()
				shardMgr.On("UpdateShard", mock.Anything, mock.Anything).
					Return(&persistence.ShardOwnershipLostError{ShardID: shardID, Msg: "lost"}).Once()
			},
			wantErr: &persistence.ShardOwnershipLostError{ShardID: shardID, Msg: "lost"},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			res := resource.NewTest(t, ctrl, metrics.History)
			hostIdentity := res.GetHostInfo().Identity()
			test.setupMocks(t, res.ShardMgr, hostIdentity)

			cfg := config.NewForTest()
			item, err := newHistoryShardsItem(res, shardID, nil, cfg, nil)
			require.NoError(t, err)

			shard, err := acquireShard(item, func(int, *historyShardsItem) {})
			res.ShardMgr.AssertExpectations(t)
			if test.wantErr != nil {
				assert.Equal(t, test.wantErr, err)
				assert.Nil(t, shard)
				return
			}
			require.NoError(t, err)

			impl := shard.(*contextImpl)
			assert.Equal(t, test.wantRangeID, impl.GetRangeID())
			assert.Equal(t, test.wantRangeID, impl.shardInfo.RangeID)
			assert.Equal(t, hostIdentity, impl.shardInfo.Owner)
			assert.Equal(t, test.wantStolenSinceRenew, impl.shardInfo.StolenSinceRenew)
			assert.Equal(t, test.wantOwnerChanged, impl.PreviousShardOwnerWasDifferent())
			assert.Equal(t, test.wantRangeID<<cfg.RangeSizeBits, impl.taskSequenceNumber)
			assert.Equal(t, (test.wantRangeID+1)<<cfg.RangeSizeBits, impl.maxTaskSequenceNumber)
			// the scheduled task read level must start from the ack level read after the fence,
			// so new timers are created above any ack level the previous owner may delete up to
			currentCluster := res.GetClusterMetadata().GetCurrentClusterName()
			assert.True(t, test.wantTimerAckLevel.Truncate(persistence.DBTimestampMinPrecision).Equal(impl.scheduledTaskMaxReadLevelMap[currentCluster]),
				"read level %v, want %v", impl.scheduledTaskMaxReadLevelMap[currentCluster], test.wantTimerAckLevel)

			// persisting the owner is part of the acquire, so the next shard info update must not be throttled
			assert.True(t, impl.GetLastUpdatedTime().IsZero())
			res.ShardMgr.On("UpdateShard", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateShardRequest) bool {
				return req.PreviousRangeID == test.wantRangeID
			})).Return(nil).Once()
			impl.Lock()
			require.NoError(t, impl.updateShardInfoLocked())
			impl.Unlock()
			res.ShardMgr.AssertExpectations(t)
			assert.False(t, impl.GetLastUpdatedTime().IsZero())
		})
	}
}
