// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package artifacts

// IsBundledRepository reports whether repository (e.g. "siderolabs/gvisor") is an extension or
// overlay image listed in a manifest the manager has already loaded, and pulled from the core
// image registry.
//
// The set is filled lazily: a repository becomes known only after the extension or overlay list
// of a Talos version that references it has been fetched (e.g. by the UI, the API or a build).
// Nothing triggers a fetch here, so unknown names cannot be used to make the factory pull manifests.
func (m *Manager) IsBundledRepository(repository string) bool {
	m.bundledReposMu.Lock()
	defer m.bundledReposMu.Unlock()

	_, ok := m.bundledRepos[repository]

	return ok
}

func (m *Manager) recordExtensionRepositories(extensions []ExtensionRef) {
	m.bundledReposMu.Lock()
	defer m.bundledReposMu.Unlock()

	for _, ext := range extensions {
		repo := ext.TaggedReference.RepositoryStr()

		// extensions from the extra registry can't be reached through the core registry
		if ext.pullReference.Context().Name() != m.imageRegistry.Repo(repo).Name() {
			continue
		}

		m.bundledRepos[repo] = struct{}{}
	}
}

func (m *Manager) recordOverlayRepositories(overlays []OverlayRef) {
	m.bundledReposMu.Lock()
	defer m.bundledReposMu.Unlock()

	// overlays are always pulled from the core registry, see fetchOverlayImage
	for _, overlay := range overlays {
		m.bundledRepos[overlay.TaggedReference.RepositoryStr()] = struct{}{}
	}
}
