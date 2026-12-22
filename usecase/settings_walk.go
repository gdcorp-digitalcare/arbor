package usecase

import "github.com/loaapp/arbor/domain"

// The configuration's walk (docs/configuration-model.md §6): the use cases
// that write or describe an app's configuration take the node's walk, the
// kernel's sections and the components' (the root composes it from the
// node's modules, catalog.ComposeSettings), so a module's section is
// checked, described and resolved as the kernel's are. A nil walk is the
// kernel's alone.

// withSections is err (a settings validation's refusal, or nil) with the
// walk's details of the components' sections added (SettingsWalk.SectionDetails).
func withSections(err error, details []domain.Detail) error {
	if len(details) == 0 {
		return err
	}
	if err == nil {
		return domain.Invalid("invalid app settings", details...)
	}
	e := domain.As(err)
	if e == nil {
		return err
	}
	return e.WithDetails(details...)
}

// validateShape is domain.ValidateSettingsShape with the components'
// sections checked by w.
func validateShape(w *domain.SettingsWalk, s domain.AppSettings, apis []string) error {
	return withSections(domain.ValidateSettingsShape(s, apis...), componentDetails(w, s))
}

// validateSettings is domain.ValidateSettings with the components' sections
// checked by w.
func validateSettings(w *domain.SettingsWalk, s domain.AppSettings, m domain.Manifest, apis []string) error {
	return withSections(domain.ValidateSettings(s, m, apis...), componentDetails(w, s))
}

// componentDetails is what the walk says of s's components: their sections
// (SettingsWalk.SectionDetails), their capabilities' narrowing
// (SettingsWalk.CapabilityDetails) and the environment variables a value
// names beyond the node's list (SettingsWalk.EnvRefDetails), and a header naming a credential source
// the node does not define or does not admit the app to (SettingsWalk.CredentialRefDetails).
func componentDetails(w *domain.SettingsWalk, s domain.AppSettings) []domain.Detail {
	return append(append(append(w.SectionDetails(s), w.CapabilityDetails(s)...), w.EnvRefDetails(s)...), w.CredentialRefDetails(s)...)
}
