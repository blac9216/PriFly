package bundle

import "os"

// Contents reads the manifest in dir and each file that it names, by path, for a check elsewhere. It
// judges nothing but that it can read them: a file that it can't read gives a reason.
func Contents(dir string) (files map[string][]byte, reason string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "the bundle directory cannot be opened"
	}
	defer root.Close()
	raw, reason := ReadRegular(root, "bundle.json")
	if reason != "" {
		return nil, "bundle.json " + reason
	} else if countValues(raw) > MaxValues {
		return nil, "bundle.json holds too many JSON values"
	}
	files, total := map[string][]byte{"bundle.json": raw}, 0
	doc, _ := decodeValue(raw)
	top, _ := doc.(map[string]any)
	list, _ := top["artifacts"].([]any)
	for _, a := range list {
		entry, _ := a.(map[string]any)
		name, _ := entry["path"].(string)
		if files[name], reason = ReadRegular(root, name); reason != "" {
			return nil, "a file that bundle.json names " + reason
		}
		if total += len(files[name]); total > MaxArtifactBytes {
			return nil, "its files are too large together"
		}
	}
	return files, ""
}
