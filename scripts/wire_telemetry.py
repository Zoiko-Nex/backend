import os
import re

services_dir = "services"
for service_name in os.listdir(services_dir):
    service_path = os.path.join(services_dir, service_name)
    if not os.path.isdir(service_path):
        continue
    
    main_path = os.path.join(service_path, "cmd", "server", "main.go")
    if not os.path.exists(main_path):
        continue
    
    print(f"Modifying {main_path}...")
    with open(main_path, "r", encoding="utf-8") as f:
        content = f.read()
    
    # 1. Add telemetry import if missing
    telemetry_import = '"github.com/zoiko/zoikonex/packages/platform/telemetry"'
    if telemetry_import in content:
        print(f"  Already imported telemetry in {service_name}")
        continue
    
    # Find import block and insert it
    import_match = re.search(r'import\s*\((.*?)\)', content, re.DOTALL)
    if not import_match:
        print(f"  Could not find import block in {service_name}")
        continue
    
    imports = import_match.group(1)
    new_imports = imports + f'\n\t{telemetry_import}'
    # Only add "time" if it's not already imported in the import block
    if not re.search(r'"time"', imports):
        new_imports += '\n\t"time"'
        
    content = content.replace(imports, new_imports)
    
    # 2. Add telemetry initialization right after _ = godotenv.Load() or start of main()
    init_code = f"""
	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "{service_name}")
	if err != nil {{
		slog.Error("failed to initialize OpenTelemetry", slog.String("error", err.Error()))
	}} else {{
		defer func() {{
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			if err := shutdownTelemetry(shutdownCtx); err != nil {{
				slog.Error("failed to shutdown OpenTelemetry", slog.String("error", err.Error()))
			}}
		}}()
	}}
"""
    
    # Let's insert it after the first occurrence of godotenv.Load()
    if "_ = godotenv.Load()" in content:
        content = content.replace("_ = godotenv.Load()", "_ = godotenv.Load()\n" + init_code)
    else:
        # fallback: insert at the start of func main()
        main_def = "func main() {"
        content = content.replace(main_def, main_def + init_code)
        
    # 3. Replace logger setup with telemetry.SetupLogger
    # First handle any trailing brace/indent versions of slog.New
    content = re.sub(
        r'logger\s*:=\s*slog\.New\(slog\.NewJSONHandler\(os\.Stdout,\s*&slog\.HandlerOptions\{\s*Level:\s*slog\.LevelInfo,\s*\}\)\)',
        f'logger := telemetry.SetupLogger("{service_name}")',
        content,
        flags=re.DOTALL
    )
    content = re.sub(
        r'logger\s*:=\s*slog\.New\(slog\.NewJSONHandler\(os\.Stdout,\s*&slog\.HandlerOptions\{\s*Level:\s*slog\.LevelInfo\s*\}\)\)',
        f'logger := telemetry.SetupLogger("{service_name}")',
        content,
        flags=re.DOTALL
    )
    content = re.sub(
        r'logger\s*:=\s*slog\.New\(slog\.NewJSONHandler\(os\.Stdout,\s*nil\)\)',
        f'logger := telemetry.SetupLogger("{service_name}")',
        content,
        flags=re.DOTALL
    )
    
    # General regex replacement for slog.New(slog.NewJSONHandler(...))
    logger_pattern = r'logger\s*:=\s*slog\.New\(slog\.NewJSONHandler\(os\.Stdout,\s*&slog\.HandlerOptions\{.*?\}\)\)'
    content = re.sub(logger_pattern, f'logger := telemetry.SetupLogger("{service_name}")', content, flags=re.DOTALL)
    
    with open(main_path, "w", encoding="utf-8") as f:
        f.write(content)

print("Wiring completed!")
