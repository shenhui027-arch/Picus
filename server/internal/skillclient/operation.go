package skillclient

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"picus/internal/skilltool"
)

func selectVariants(component string, detected Detected, variants []skilltool.Variant) []int {
	var order []int
	version, versionKnown := skilltool.DetectedVersion(component, detected.Raw, detected.Traits)
	info, _ := skilltool.LookupComponent(component)
	for i, variant := range variants {
		if versionKnown && !version.Matches(variant.Versions) {
			continue
		}
		complete, matches := versionKnown, true
		for key, value := range variant.When {
			actual := version.Traits[key]
			if actual == "" {
				complete = false
			} else if actual != value && info.TraitAliases[key][actual] != value {
				matches = false
				break
			}
		}
		if matches {
			order = append(order, i)
			if complete {
				// A definite match ends the search after any earlier candidates.
				return order
			}
		}
	}
	return order
}

func variantName(variant skilltool.Variant) string {
	versions := strings.Join(strings.Fields(variant.Versions), " ")
	if versions == "" {
		versions = "any"
	}
	for _, key := range slices.Sorted(maps.Keys(variant.When)) {
		versions += " " + key + "=" + variant.When[key]
	}
	return versions
}

// RunOperation uses a separate output sink for prechecks. Only the operation output is retained.
func RunOperation(component string, detected Detected, op *skilltool.Operation, values map[string]string,
	run func(Call) error, probe func(Call) (string, error)) (variant string, attempts int, unavailable string, err error) {
	order := selectVariants(component, detected, op.Variants)
	if len(order) == 0 {
		choices := make([]string, len(op.Variants))
		for i, v := range op.Variants {
			choices[i] = variantName(v)
		}
		return "", 0, "", &Error{Kind: KindNoVariant, Msg: component + " " + detected.Raw +
			" 没有适用的写法（目录里有：" + strings.Join(choices, "、") + "）"}
	}
	if unavailable, err = runPrechecks(op.Requires, detected.Traits, probe); unavailable != "" || err != nil {
		return
	}
	for _, i := range order {
		v := op.Variants[i]
		variant = variantName(v)
		request, renderErr := skilltool.RenderRequest(component, v.Request, values)
		if renderErr != nil {
			return variant, attempts, "", Errorf(KindConfig, "%s", renderErr)
		}
		if refusal := skilltool.CheckOperationRequest(component, request); refusal != nil {
			return variant, attempts, "", refusal
		}
		if unavailable, err = runPrechecks(v.Requires, detected.Traits, probe); unavailable != "" || err != nil {
			return
		}
		attempts++
		err = run(Call{Request: request, Traits: detected.Traits, operation: true})
		if !serverOperationError(err) {
			break
		}
	}
	return
}

func runPrechecks(checks []skilltool.Precheck, traits map[string]string, probe func(Call) (string, error)) (string, error) {
	for _, check := range checks {
		pattern, err := regexp.Compile("\\A(?:" + check.Expect + ")\\z")
		if err != nil {
			return "", Errorf(KindConfig, "invalid precheck pattern: %s", check.Name)
		}
		output, err := probe(Call{Request: check.Request, Traits: traits})
		if serverOperationError(err) {
			return check.Message, nil
		}
		if err != nil {
			return "", err
		}
		if !pattern.MatchString(strings.TrimSpace(output)) {
			return check.Message, nil
		}
	}
	return "", nil
}

func serverOperationError(err error) bool {
	var clientErr *Error
	return errors.As(err, &clientErr) && clientErr.Kind == KindServer
}
