package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"

	"github.com/fisayoafolayan/kiln/internal/bobadapter"
	"github.com/fisayoafolayan/kiln/internal/bobversion"
	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/generator"
	"github.com/fisayoafolayan/kiln/internal/gomod"
	"github.com/spf13/cobra"
	"github.com/stephenafamo/bob/gen"
	"github.com/stephenafamo/bob/gen/drivers"
	"github.com/stephenafamo/bob/gen/plugins"

	mysqldriver "github.com/stephenafamo/bob/gen/bobgen-mysql/driver"
	psqldriver "github.com/stephenafamo/bob/gen/bobgen-psql/driver"
	sqlitedriver "github.com/stephenafamo/bob/gen/bobgen-sqlite/driver"
)

func generateCmd() *cobra.Command {
	var (
		table string
		noBob bool
		force bool
	)

	cmd := &cobra.Command{
		Use:   "generate",
		Short: "Generate Go code from your database schema",
		Long: `Generates your full API layer from the database schema.

kiln reads your database schema then generates models, store,
handlers, router, and OpenAPI spec.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgFile)
			if err != nil {
				return err
			}

			if cfg.Bob.IsEnabled() && !noBob {
				fmt.Println("  Reading database schema...")
				if err := runBobWithKiln(cfg, table, force); err != nil {
					return fmt.Errorf("failed: %w\n\n"+
						"  Make sure your database is running and the DSN in kiln.yaml is correct", err)
				}
			} else {
				fmt.Println("  Parsing existing models...")
				schema, err := parseBobModels(cfg)
				if err != nil {
					return err
				}
				if table != "" {
					schema, err = schema.FilterTable(table)
					if err != nil {
						return err
					}
				}
				g := generator.New(cfg, schema)
				g.SetForce(force)
				if err := g.Run(os.Stdout); err != nil {
					return err
				}
			}

			ensureBobRequirement(cmd.Context(), cfg.Bob.IsEnabled() && !noBob)
			return nil
		},
	}

	cmd.Flags().StringVar(&table, "table", "", "only regenerate a specific table")
	cmd.Flags().BoolVar(&noBob, "no-bob", false, "skip schema reading, use existing models")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite files even if they have been manually edited")

	return cmd
}

type kilnPlugin[T, C, I any] struct {
	cfg   *config.Config
	table string
	force bool
	ran   bool
}

func (p *kilnPlugin[T, C, I]) Name() string { return "kiln" }

func (p *kilnPlugin[T, C, I]) PlugDBInfo(info *drivers.DBInfo[T, C, I]) error {
	p.ran = true
	driver := bobadapter.DriverFromString(p.cfg.Database.Driver)

	exclude := make(map[string]bool)
	for _, name := range p.cfg.Tables.Exclude {
		exclude[name] = true
	}

	schema := bobadapter.ConvertDBInfo(info, driver, exclude)
	fmt.Printf("  ✓ Found %d tables\n", len(schema.Tables))

	// Config enum overrides take precedence over auto-detected.
	for _, t := range schema.Tables {
		override := p.cfg.OverrideFor(t.Name)
		for _, c := range t.Columns {
			if vals := override.EnumValuesFor(c.Name); len(vals) > 0 {
				c.EnumValues = vals
			}
		}
	}

	if p.table != "" {
		var err error
		schema, err = schema.FilterTable(p.table)
		if err != nil {
			return err
		}
	}

	g := generator.New(p.cfg, schema)
	g.SetForce(p.force)
	return g.Run(os.Stdout)
}

func runBobWithKiln(cfg *config.Config, table string, force bool) error {
	dsn, err := cfg.Database.ResolvedDSN()
	if err != nil {
		return fmt.Errorf("resolving database DSN: %w", err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	modelsDir := cfg.Bob.ModelsDir
	if modelsDir == "" {
		modelsDir = "./models"
	}

	bobConfig := gen.Config[any]{}
	bobState := &gen.State[any]{Config: bobConfig}

	pluginsCfg := plugins.Config{}
	pluginsCfg.Models.Destination = modelsDir
	pluginsCfg.Models.Pkgname = "models"
	pluginsCfg.DBInfo.Destination = "dbinfo"
	pluginsCfg.DBInfo.Pkgname = "dbinfo"

	switch cfg.Database.Driver {
	case "postgres":
		driverCfg := psqldriver.Config{}
		driverCfg.Dsn = dsn
		bobPlugins := plugins.Setup[any, any, psqldriver.IndexExtra](pluginsCfg, gen.PSQLTemplates)
		kiln := &kilnPlugin[any, any, psqldriver.IndexExtra]{cfg: cfg, table: table, force: force}
		return runBob(ctx, bobState, psqldriver.New(driverCfg), kiln, &kiln.ran, bobPlugins)

	case "mysql":
		driverCfg := mysqldriver.Config{}
		driverCfg.Dsn = dsn
		bobPlugins := plugins.Setup[any, any, any](pluginsCfg, gen.MySQLTemplates)
		kiln := &kilnPlugin[any, any, any]{cfg: cfg, table: table, force: force}
		return runBob(ctx, bobState, mysqldriver.New(driverCfg), kiln, &kiln.ran, bobPlugins)

	case "sqlite":
		driverCfg := sqlitedriver.Config{}
		driverCfg.Dsn = dsn
		bobPlugins := plugins.Setup[any, any, sqlitedriver.IndexExtra](pluginsCfg, gen.SQLiteTemplates)
		kiln := &kilnPlugin[any, any, sqlitedriver.IndexExtra]{cfg: cfg, table: table, force: force}
		return runBob(ctx, bobState, sqlitedriver.New(driverCfg), kiln, &kiln.ran, bobPlugins)

	default:
		return fmt.Errorf("unsupported database driver: %s", cfg.Database.Driver)
	}
}

// runBob runs bob's pipeline with the kiln plugin appended. Bob silently skips
// plugins whose type parameters don't match the driver's, which would leave the
// API layer ungenerated while reporting success, so it verifies the plugin ran.
func runBob[T, C, I any](
	ctx context.Context,
	state *gen.State[C],
	driver drivers.Interface[T, C, I],
	kiln gen.Plugin,
	ran *bool,
	bobPlugins []gen.Plugin,
) error {
	if err := gen.Run(ctx, state, driver, append(bobPlugins, kiln)...); err != nil {
		return err
	}
	if !*ran {
		return errors.New("bob did not call the kiln plugin (plugin and driver type parameters differ?)")
	}
	return nil
}

// ensureBobRequirement makes the generated project's go.mod require the bob
// version kiln generates against. Without it the first `go mod tidy` picks the
// latest bob, which the generated code may not compile with.
func ensureBobRequirement(ctx context.Context, regeneratedModels bool) {
	required, err := gomod.Requirement("go.mod", bobversion.Module)
	if err != nil {
		return // no go.mod: nothing to update
	}

	if required == bobversion.Supported {
		return
	}
	// Models rewritten by this run come from the bob version kiln embeds, so an
	// older requirement would not compile. With --no-bob the models are the
	// user's, so their pin is left alone.
	if required != "" && !regeneratedModels {
		fmt.Printf("  [kiln] go.mod requires bob %s; kiln generates against %s.\n"+
			"         To match: go get %s@%s\n", required, bobversion.Supported, bobversion.Module, bobversion.Supported)
		return
	}

	// `go get` also records the go.sum entries the first build needs.
	if out, err := exec.CommandContext(ctx, "go", "get", bobversion.Module+"@"+bobversion.Supported).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "  ⚠ could not set bob to %s in go.mod: %v\n%s    Run: go get %s@%s\n", bobversion.Supported, err, out, bobversion.Module, bobversion.Supported)
		return
	}
	_ = gomod.MarkDirect("go.mod", bobversion.Module)
	if required == "" {
		fmt.Printf("  ✓ pinned %s %s in go.mod\n", bobversion.Module, bobversion.Supported)
	} else {
		fmt.Printf("  ✓ updated %s in go.mod: %s → %s\n", bobversion.Module, required, bobversion.Supported)
	}
}
