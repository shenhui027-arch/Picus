package skillclient

import (
	"database/sql"
	"fmt"
	"io"
	"time"
)

// WriteSQLRows formats SQL rows and stops at the first write error, including ErrOutputFull.
// The caller owns rows and closes it. NULL is empty in psql styles and "NULL" in MySQL styles.
func WriteSQLRows(out io.Writer, rows *sql.Rows, style Style) error {
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	for i := range values {
		dest[i] = &values[i]
	}
	writer := rowWriter{out: out, cols: cols, style: style, limit: (Call{}).rowLimit(), maskSQL: true}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		row := make([]string, len(cols))
		for i, value := range values {
			switch v := value.(type) {
			case nil:
				if style <= StyleBatchNoHeader {
					row[i] = "NULL"
				}
			case []byte:
				row[i] = string(v)
			case time.Time:
				row[i] = v.Format(time.RFC3339Nano)
			default:
				row[i] = fmt.Sprint(v)
			}
		}
		if err := writer.add(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return writer.done()
}

