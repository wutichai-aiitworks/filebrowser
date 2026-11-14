package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/filebrowser/filebrowser/v2/version"
)

func init() {
	rootCmd.AddCommand(versionCmd)
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version number",
	Run: func(_ *cobra.Command, _ []string) {
		// Version is already the display form (<tag> or <branch>_<sha>; see
		// scripts/version.sh), so print it verbatim rather than prefixing "v".
		fmt.Println("File Browser " + version.Version + " (" + version.CommitSHA + ")")
	},
}
