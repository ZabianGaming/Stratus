// Command pcs-rclone is rclone v1.76.x with only the commands and backends the
// pCloud Sync agent needs, plus the maintained `ondemand` CFAPI engine
// (ADR-0003). It is assembled into a pinned rclone checkout by fork/build.sh.
package main

import (
	_ "github.com/rclone/rclone/backend/alias"
	_ "github.com/rclone/rclone/backend/local"
	_ "github.com/rclone/rclone/backend/memory"
	_ "github.com/rclone/rclone/backend/pcloud"
	_ "github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/cmd"
	_ "github.com/rclone/rclone/cmd/lsjson"
	_ "github.com/rclone/rclone/cmd/ondemand"
	_ "github.com/rclone/rclone/cmd/pcsmount"
	_ "github.com/rclone/rclone/cmd/version"
	_ "github.com/rclone/rclone/lib/plugin"
)

func main() {
	cmd.Main()
}
