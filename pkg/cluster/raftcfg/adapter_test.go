package raftcfg

import (
	"testing"

	"github.com/BAN1ce/skyTree/config"
	dbconfig "github.com/lni/dragonboat/v3/config"
	"github.com/stretchr/testify/require"
)

func TestSmallLogDB(t *testing.T) {
	cfg := NodeHostConfig(config.Cluster{DataDir: "data", LocalNodeID: 3})
	require.Equal(t, dbconfig.GetSmallMemLogDBConfig(), cfg.Expert.LogDB)
	require.EqualValues(t, 16<<20, cfg.Expert.LogDB.KVWriteBufferSize)
	require.Equal(t, dbconfig.GetDefaultLogDBConfig().Shards, cfg.Expert.LogDB.Shards)
	require.Equal(t, "data_wal_3", cfg.WALDir)
	require.Equal(t, "data_3", cfg.NodeHostDir)
}
