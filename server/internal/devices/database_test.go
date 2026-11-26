package devices

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/testdb"
)

var testDatabase = testdb.New("devices")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

// DatabaseForTest shares the package's pool with the external devices tests.
func DatabaseForTest(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return testDatabase.Pool(t)
}
