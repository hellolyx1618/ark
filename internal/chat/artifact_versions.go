package chat

// latestArtifacts 按文件名归并生成物，保留版本号最大的那一项。
// Session.Artifacts 保存全部版本；侧边栏只需要每个名称的最新版本。
func latestArtifacts(artifacts []*Artifact) []*Artifact {
	latest := make(map[string]*Artifact)
	order := make([]string, 0)
	for _, a := range artifacts {
		if a == nil || a.Name == "" {
			continue
		}
		current, ok := latest[a.Name]
		if !ok {
			latest[a.Name] = a
			order = append(order, a.Name)
			continue
		}
		if a.Version > current.Version {
			latest[a.Name] = a
		}
	}
	out := make([]*Artifact, 0, len(order))
	for _, name := range order {
		out = append(out, latest[name])
	}
	return out
}
