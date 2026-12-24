package postgres

import (
	"database/sql"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

// TestUnbatchedRangeDeleteBounds runs the unbatched range-delete queries (used when
// PageSize <= 0) against an in-memory SQLite database and checks that they honour the
// [InclusiveMinTaskID, ExclusiveMaxTaskID) contract their callers rely on. Only the $N
// placeholders are rewritten; the WHERE clauses are executed as written.
func TestUnbatchedRangeDeleteBounds(t *testing.T) {
	placeholder := regexp.MustCompile(`\$(\d+)`)

	tests := []struct {
		name  string
		table string
		query string
		args  []interface{}
		want  []int64
	}{
		{
			name:  "transfer tasks: delete [2, 4)",
			table: "transfer_tasks",
			query: rangeDeleteTransferTaskQuery,
			args:  []interface{}{1, 2, 4}, // shard_id, InclusiveMinTaskID, ExclusiveMaxTaskID
			want:  []int64{1, 4, 5},
		},
		{
			name:  "replication tasks: delete < 4",
			table: "replication_tasks",
			query: rangeDeleteReplicationTaskQuery,
			args:  []interface{}{1, 4}, // shard_id, ExclusiveMaxTaskID
			want:  []int64{4, 5},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := sql.Open("sqlite3", ":memory:")
			require.NoError(t, err)
			defer db.Close()
			db.SetMaxOpenConns(1)

			_, err = db.Exec(`CREATE TABLE ` + tt.table + ` (shard_id INTEGER, task_id INTEGER, PRIMARY KEY (shard_id, task_id))`)
			require.NoError(t, err)
			for id := 1; id <= 5; id++ {
				_, err = db.Exec(`INSERT INTO `+tt.table+` VALUES (1, ?)`, id)
				require.NoError(t, err)
			}

			_, err = db.Exec(placeholder.ReplaceAllString(tt.query, "?$1"), tt.args...)
			require.NoError(t, err)

			rows, err := db.Query(`SELECT task_id FROM ` + tt.table + ` WHERE shard_id = 1 ORDER BY task_id`)
			require.NoError(t, err)
			defer rows.Close()
			var got []int64
			for rows.Next() {
				var id int64
				require.NoError(t, rows.Scan(&id))
				got = append(got, id)
			}
			require.NoError(t, rows.Err())
			require.Equal(t, tt.want, got)
		})
	}
}
