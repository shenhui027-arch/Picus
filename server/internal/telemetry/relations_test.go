package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestExporterRelationsReadComponentRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.FormValue("query")
		var result string
		switch {
		case strings.Contains(query, "mysql_slave_status_slave_io_running"):
			result = `[
				{"metric":{"job":"mysql","instance":"replica","master_host":"db","channel_name":"first"},"value":[1790000000,"1"]},
				{"metric":{"job":"mysql","instance":"replica","master_host":"db","channel_name":"second"},"value":[1790000000,"1"]},
				{"metric":{"job":"mysql","instance":"fractional","master_host":"db"},"value":[1790000000,"1"]},
				{"metric":{"job":"mysql","instance":"different_labels","master_host":"db"},"value":[1790000000,"1"]},
				{"metric":{"job":"mysql","instance":"explicit","master_host":"db:3309"},"value":[1790000000,"1"]}
			]`
		case strings.Contains(query, "mysql_slave_status_master_port"):
			result = `[
				{"metric":{"job":"mysql","instance":"replica","master_host":"db","channel_name":"second"},"value":[1790000000,"3308"]},
				{"metric":{"channel_name":"first","master_host":"db","instance":"replica","job":"mysql"},"value":[1790000000,"3307"]},
				{"metric":{"job":"mysql","instance":"fractional","master_host":"db"},"value":[1790000000,"3306.5"]},
				{"metric":{"job":"mysql","instance":"different_labels","master_host":"db","extra":"label"},"value":[1790000000,"3310"]},
				{"metric":{"job":"mysql","instance":"explicit","master_host":"db:3309"},"value":[1790000000,"3311"]}
			]`
		case strings.Contains(query, "redis_slave_info"):
			result = `[{"metric":{"job":"redis","instance":"cache","master_host":"primary","master_port":"6379"},"value":[1790000000,"1"]}]`
		case strings.Contains(query, "redis_sentinel_master_status"):
			result = `[{"metric":{"job":"redis","instance":"sentinel","master_address":"[2001:db8::2]:6380","master_name":"group"},"value":[1790000000,"1"]}]`
		case strings.Contains(query, "kafka_broker_info"):
			result = `[{"metric":{"job":"kafka","instance":"broker","address":"2001:db8::3"},"value":[1790000000,"1"]}]`
		default:
			http.Error(w, "unexpected query", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
	}))
	defer server.Close()
	got, err := newModule(server.URL, "", "").ExporterRelations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []ExporterRelation{
		{Rule: "kafka_broker", Job: "kafka", Instance: "broker", PeerHost: "2001:db8::3"},
		{Rule: "mysql_replica", Job: "mysql", Instance: "different_labels", PeerHost: "db"},
		{Rule: "mysql_replica", Job: "mysql", Instance: "explicit", PeerHost: "db", PeerPort: 3309},
		{Rule: "mysql_replica", Job: "mysql", Instance: "fractional", PeerHost: "db"},
		{Rule: "mysql_replica", Job: "mysql", Instance: "replica", PeerHost: "db", PeerPort: 3307},
		{Rule: "mysql_replica", Job: "mysql", Instance: "replica", PeerHost: "db", PeerPort: 3308},
		{Rule: "redis_replica", Job: "redis", Instance: "cache", PeerHost: "primary", PeerPort: 6379},
		{Rule: "redis_sentinel", Job: "redis", Instance: "sentinel", PeerHost: "2001:db8::2", PeerPort: 6380, Name: "group"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("relations = %+v, want %+v", got, want)
	}
}
