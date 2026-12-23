package pluginhost

import (
	"bytes"
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// upgradeLegacy seeds the approved script for packages stored by the ZIP installer.
func (s *Service) upgradeLegacy(ctx context.Context) error {
	rows, err := s.q.ListLegacyPluginPackages(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		pkg, err := unpack(row.Package)
		if err != nil {
			return fmt.Errorf("read installed plugin %q: %w", row.Name, err)
		}
		if pkg.view.Digest != row.Digest || pkg.view.Manifest.Name != row.Name || !bytes.Equal(pkg.manifest, []byte(row.Manifest)) {
			return fmt.Errorf("installed plugin %q does not match its approved ZIP", row.Name)
		}
		if builtin, ok := s.builtins[row.Name]; ok && len(builtin.archive) != 0 && samePermissions(builtin.view.Permissions, pkg.view.Permissions) {
			oldManifest, oldScript, err := packageFiles(builtin.archive)
			if err != nil {
				return err
			}
			if bytes.Equal(pkg.manifest, oldManifest) && bytes.Equal(pkg.script, oldScript) &&
				sourceHandlers(pkg.view.Manifest) == sourceHandlers(builtin.view.Manifest) {
				pkg = builtin
			}
		}
		if err := s.q.SaveLegacyPluginScript(ctx, sqlc.SaveLegacyPluginScriptParams{
			Name: row.Name, Script: pkg.script, Manifest: string(pkg.manifest), Digest: pkg.view.Digest,
		}); err != nil {
			return err
		}
	}
	return nil
}
