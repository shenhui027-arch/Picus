package skillclient

import (
	"errors"
	"strings"

	"picus/internal/skilltool"
)

func selectVariants(component, rawVersion string, variants []skilltool.Variant) (order []int, known bool) {
	v, known := skilltool.ParseVersion(component, rawVersion)
	for i, variant := range variants {
		if !known {
			order = append(order, i)
		} else if (variant.Flavor == "" || variant.Flavor == v.Flavor) && v.Matches(variant.Versions) {
			return []int{i}, true
		}
	}
	return order, known
}

func variantName(variant skilltool.Variant) string {
	versions := strings.Join(strings.Fields(variant.Versions), " ")
	if versions == "" {
		versions = "any"
	}
	if variant.Flavor != "" {
		return versions + " " + variant.Flavor
	}
	return versions
}

// RunOperation selects, renders and validates catalog variants. The caller owns the per-attempt
// output buffer and only keeps it on success.
func RunOperation(component, rawVersion string, op *skilltool.Operation, values map[string]string, run func(Call) error) (variant string, attempts int, err error) {
	order, known := selectVariants(component, rawVersion, op.Variants)
	if len(order) == 0 {
		choices := make([]string, len(op.Variants))
		for i, v := range op.Variants {
			choices[i] = variantName(v)
		}
		return "", 0, &Error{Kind: KindNoVariant, Msg: component + " " + rawVersion +
			" 没有适用的写法（目录里有：" + strings.Join(choices, "、") + "）"}
	}
	for _, i := range order {
		v := op.Variants[i]
		variant = variantName(v)
		attempts++
		request, renderErr := skilltool.RenderRequest(v.Request, values)
		if renderErr != nil {
			return variant, attempts, Errorf(KindConfig, "%s", renderErr)
		}
		if refusal := skilltool.CheckOperationRequest(component, request); refusal != nil {
			err = refusal
			continue
		}
		err = run(Call{Request: request})
		var clientErr *Error
		if err == nil || known || !errors.As(err, &clientErr) || clientErr.Kind != KindServer {
			break
		}
	}
	return variant, attempts, err
}
