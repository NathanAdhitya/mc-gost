package gosttunnel

import (
	"fmt"

	gostlogger "github.com/go-gost/core/logger"

	"mc-gost/internal/logging"
)

// gostLogger adapts mc-gost's logger to the interface GOST components expect.
// GOST turns any nil logger into a panic on error paths, so a non-nil adapter
// is always supplied. Fields are intentionally dropped: they can contain
// remote addresses but must never add config or key material to logs.
type gostLogger struct {
	logger *logging.Logger
}

func (l gostLogger) WithFields(map[string]any) gostlogger.Logger { return l }

func (l gostLogger) Trace(args ...any)                 { l.logger.Debugf("%s", fmt.Sprint(args...)) }
func (l gostLogger) Tracef(format string, args ...any) { l.logger.Debugf(format, args...) }
func (l gostLogger) Debug(args ...any)                 { l.logger.Debugf("%s", fmt.Sprint(args...)) }
func (l gostLogger) Debugf(format string, args ...any) { l.logger.Debugf(format, args...) }
func (l gostLogger) Info(args ...any)                  { l.logger.Infof("%s", fmt.Sprint(args...)) }
func (l gostLogger) Infof(format string, args ...any)  { l.logger.Infof(format, args...) }
func (l gostLogger) Warn(args ...any)                  { l.logger.Warnf("%s", fmt.Sprint(args...)) }
func (l gostLogger) Warnf(format string, args ...any)  { l.logger.Warnf(format, args...) }
func (l gostLogger) Error(args ...any)                 { l.logger.Errorf("%s", fmt.Sprint(args...)) }
func (l gostLogger) Errorf(format string, args ...any) { l.logger.Errorf(format, args...) }
func (l gostLogger) Fatal(args ...any)                 { l.logger.Errorf("%s", fmt.Sprint(args...)) }
func (l gostLogger) Fatalf(format string, args ...any) { l.logger.Errorf(format, args...) }

func (l gostLogger) GetLevel() gostlogger.LogLevel { return gostlogger.InfoLevel }
func (l gostLogger) IsLevelEnabled(gostlogger.LogLevel) bool {
	return true
}
