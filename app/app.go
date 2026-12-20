package app

import (
	"errors"
	"log"

	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/core"
	"github.com/alireza0/s-ui/cronjob"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/logger"
	"github.com/alireza0/s-ui/service"
	"github.com/alireza0/s-ui/sub"
	"github.com/alireza0/s-ui/web"

	"github.com/op/go-logging"
)

type APP struct {
	service.SettingService
	configService      *service.ConfigService
	webServer          *web.Server
	subServer          *sub.Server
	cronJob            *cronjob.CronJob
	logger             *logging.Logger
	core               *core.Core
	saveTraffic        bool
	statsBucketSeconds int64
}

func NewApp() *APP {
	return &APP{}
}

func (a *APP) Init() error { return a.InitMode("legacy") }

func (a *APP) InitMode(mode string) error {
	if err := service.ValidateRuntimeMode(mode); err != nil {
		return err
	}
	log.Printf("runtime mode: %s", mode)
	log.Printf("%v %v", config.GetName(), config.GetVersion())

	a.initLog()

	err := database.InitDB(config.GetDBPath())
	if err != nil {
		return err
	}
	if err := service.MigrateRemoteNodes(database.GetDB()); err != nil {
		return err
	}

	if mode != "controller" {
		active, e := service.HandoffOpen(database.GetDB())
		if e != nil {
			return e
		}
		if active {
			return errors.New("cannot start embedded core during an open handoff")
		}
	}
	// Init Setting
	a.SettingService.GetAllSetting()

	a.core = nil
	if mode != "controller" {
		a.core = core.NewCore()
	}
	a.configService = service.InitRuntime(mode, a.core)

	a.cronJob = cronjob.NewCronJob()
	a.webServer = web.NewServer()
	a.subServer = sub.NewServer()

	return nil
}

func (a *APP) Start() error {
	loc, err := a.SettingService.GetTimeLocation()
	if err != nil {
		return err
	}

	trafficAge, err := a.SettingService.GetTrafficAge()
	if err != nil {
		return err
	}

	statsBucketSeconds, err := a.SettingService.GetStatsBucketSeconds()
	if err != nil {
		return err
	}

	a.saveTraffic, a.statsBucketSeconds = trafficAge > 0, statsBucketSeconds
	err = a.cronJob.Start(loc, trafficAge, statsBucketSeconds)
	if err != nil {
		return err
	}

	err = a.webServer.Start()
	if err != nil {
		return err
	}

	err = a.subServer.Start()
	if err != nil {
		return err
	}

	if a.core == nil {
		return nil
	}
	// StartCore does nothing while maintenance is on, so say why rather than
	// leave the operator looking at a panel that came up with no core.
	if maintenance, mErr := a.SettingService.GetMaintenance(); mErr == nil && maintenance {
		logger.Warning("maintenance mode is on: core not started, clients cannot connect")
	} else {
		err = a.configService.StartCore()
		if err != nil {
			logger.Error(err)
		}
	}

	return nil
}

func (a *APP) Stop() { _ = a.Shutdown() }
func (a *APP) Shutdown() error {
	var result error
	a.cronJob.Stop()
	err := a.subServer.Stop()
	if err != nil {
		result = err
		logger.Warning("stop Sub Server err:", err)
	}
	err = a.webServer.Stop()
	if err != nil {
		result = err
		logger.Warning("stop Web Server err:", err)
	}
	// Only the embedded owner can drain the local session tracker. A clean
	// sample still requires operators to drain active connections first.
	if a.core != nil && a.core.IsRunning() {
		if err := new(service.StatsService).SaveStats(a.saveTraffic, a.statsBucketSeconds); err != nil {
			result = err
			logger.Error("final embedded traffic sample failed: ", err)
		} else {
			logger.Info("final embedded traffic sample complete")
		}
	}
	err = a.configService.StopCore()
	if err != nil {
		result = err
		logger.Warning("stop Core err:", err)
	}
	return result
}

func (a *APP) initLog() {
	switch config.GetLogLevel() {
	case config.Debug:
		logger.InitLogger(logging.DEBUG)
	case config.Info:
		logger.InitLogger(logging.INFO)
	case config.Warn:
		logger.InitLogger(logging.WARNING)
	case config.Error:
		logger.InitLogger(logging.ERROR)
	default:
		log.Fatal("unknown log level:", config.GetLogLevel())
	}
}

// RestartApp stops everything and starts it again. Its error used to be
// dropped: a start that failed (a certificate the panel cannot load, say) left
// the process running with no web server, so the service looked up while the
// panel could not be reached, and nothing said why.
func (a *APP) RestartApp() error {
	a.Stop()
	return a.Start()
}

func (a *APP) GetCore() *core.Core {
	return a.core
}
