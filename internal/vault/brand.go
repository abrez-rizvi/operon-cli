package vault

// Brand constants centralized here so renaming the tool is a 1-file edit.
const (
	BinaryName         = "operon"
	RepoDirName        = ".operon"
	DefaultVaultParent = ".operon"
	DefaultVaultSubdir = "vault"
	VaultEnvVar        = "OPERON_VAULT"
	HooksEnvVar        = "OPERON_HOOKS_FILE"
	HookKey            = "operon"
	ExcludeMarker      = "# operon"
	IndexFileName      = "_index.md"
	ProjectDirName     = "project"
	GlobalDirName      = "global"
	ProjectsDirName    = "projects"
)

// GlobalShelves lists the central vault shelves linked into <repo>/.operon/global/.
var GlobalShelves = []string{"knowledge", "skills", "workflows"}
