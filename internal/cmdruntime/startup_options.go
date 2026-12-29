package cmdruntime

import "flag"

type StartupOptions struct {
	ConfigFile  string
	ShowVersion bool
}

func ParseStartupOptions() StartupOptions {
	configFile := flag.String("config", "./etc/config.yaml", "config file path")
	showVersion := flag.Bool("version", false, "print version information and exit")
	flag.Parse()
	return StartupOptions{ConfigFile: *configFile, ShowVersion: *showVersion}
}
