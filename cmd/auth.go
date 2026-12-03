package cmd

import (
	"fmt"
	"strings"

	"github.com/morsev/kernus/internal/store"
	"github.com/spf13/cobra"
	"golang.org/x/crypto/bcrypt"
)

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Manage local Web UI admin credentials in SQLite",
}

var authResetCmd = &cobra.Command{
	Use:   "reset-password",
	Short: "Create or reset the local Web UI admin password",
	RunE: func(cmd *cobra.Command, _ []string) error {
		dataDir, _ := cmd.Flags().GetString("data")
		username, _ := cmd.Flags().GetString("username")
		password, _ := cmd.Flags().GetString("password")

		username = strings.TrimSpace(username)
		if username == "" {
			return fmt.Errorf("--username is required")
		}
		if len(password) < 8 {
			return fmt.Errorf("--password must be at least 8 characters")
		}

		st, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer st.Close()

		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		if err := st.UpsertUserPassword(username, string(hash)); err != nil {
			return err
		}
		fmt.Printf("✓ Password updated for local admin %q\n", username)
		return nil
	},
}

func init() {
	authResetCmd.Flags().String("data", "./data/kernus.db", "Path to Kernus SQLite database")
	authResetCmd.Flags().String("username", "admin", "Admin username")
	authResetCmd.Flags().String("password", "", "New password (min 8 chars)")
	_ = authResetCmd.MarkFlagRequired("password")

	authCmd.AddCommand(authResetCmd)
	rootCmd.AddCommand(authCmd)
}
