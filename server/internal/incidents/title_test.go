package incidents

import "testing"

func TestBuiltinAlertUsesTitleParameters(t *testing.T) {
	payload := webhookPayload{}
	alert := webhookAlert{
		Labels:      map[string]string{"alertname": "PodRestartingRepeatedly", "namespace": "prod", "pod": "orders"},
		Annotations: map[string]string{"summary": "Pod prod/orders 反复重启"},
	}
	title, message := payload.incidentTitle(alertGroup{}, alert)
	if title != "PodRestartingRepeatedly" || message.TitleKey != "alertTitles.PodRestartingRepeatedly" ||
		message.TitleParams["namespace"] != "prod" || message.TitleParams["pod"] != "orders" {
		t.Fatalf("unexpected title: %q, %+v", title, message)
	}
	alert.Labels["alertname"] = "CustomerAlert"
	if title, message := payload.incidentTitle(alertGroup{}, alert); title != alert.Annotations["summary"] || message.TitleKey != "" {
		t.Fatalf("external alert lost its title: %q, %+v", title, message)
	}
}
