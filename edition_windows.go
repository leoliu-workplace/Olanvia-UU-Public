package main

import "errors"

// Public builds can choose all currently active displays. They never run
// scheduled driver tasks or manipulate the host's display-device registry.
func managedDisplayAvailable() bool { return false }
func deviceDisabled() bool { return false }
func vddTask(string) error { return errors.New("请先在系统显示设置里配置扩展屏") }
