package inspections

import (
	"fmt"

	"picus/internal/incidents"
)

// TimelineInspectionResult is the line a failed check writes on its incident's timeline: {task,
// device, check, status}; init registers its words (English, as it always was) with incidents.
const TimelineInspectionResult = "inspection_result"

func init() {
	incidents.RegisterTimelineLine(TimelineInspectionResult, func(params map[string]any) string {
		return fmt.Sprintf("inspection task \"%s\": %s %s %s",
			incidents.ParamText(params["task"]), incidents.ParamText(params["device"]),
			incidents.ParamText(params["check"]), incidents.ParamText(params["status"]))
	})
}
