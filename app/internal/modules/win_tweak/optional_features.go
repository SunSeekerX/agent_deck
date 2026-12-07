package wintweak

import "fmt"

func optionalFeatureEnabled(states map[string]uint32, name string) (bool, error) {
	state, ok := states[name]
	if !ok {
		return false, fmt.Errorf("optional feature %s is not available", name)
	}
	switch state {
	case 1:
		return true, nil
	case 2, 3:
		return false, nil
	default:
		return false, fmt.Errorf("optional feature %s has unknown install state %d", name, state)
	}
}
