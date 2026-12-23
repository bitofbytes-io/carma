package server

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/bitofbytes-io/carma/internal/assets"
	"github.com/bitofbytes-io/carma/internal/auth"
	"github.com/bitofbytes-io/carma/internal/config"
	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
)

type Server struct {
	cfg    *config.Config
	store  repository.Store
	assets assets.Store
	auth   *auth.Service
	google auth.Google
	ui     *ui.Renderer
	static *staticAssets
	now    func() time.Time
	// readyTimeout bounds /ready's dependency checks, which run one at a time.
	readyTimeout        time.Duration
	dbCheck, assetCheck singleCheck
	// vinDecoder is nil until EnableVINDecode, which cmd/carma always calls.
	vinDecoder VINDecoder
	// recallChecker is nil until EnableRecallCheck; recallChecks tracks the
	// background checks it is running.
	recallChecker RecallChecker
	recallChecks  sync.WaitGroup
	// recallMu guards recallsClosed, set by CloseRecallChecks, after which no
	// check is started; it makes a late request unable to start one after the
	// drain has seen the WaitGroup empty.
	recallMu      sync.Mutex
	recallsClosed bool
	// recallCtx is the parent of those checks; cancelRecallChecks cuts them
	// short.
	recallCtx          context.Context
	cancelRecallChecks context.CancelFunc
	// metrics is nil until EnableMetrics; a nil *metrics.Metrics records nothing.
	metrics *metrics.Metrics
}

// EnableMetrics records request, sign-in, and upload metrics into m. Call it
// before Router.
func (s *Server) EnableMetrics(m *metrics.Metrics) {
	s.metrics = m
}

func New(cfg *config.Config, store repository.Store, assetStore assets.Store, authService *auth.Service, google auth.Google) (*Server, error) {
	static, err := newStaticAssets(os.DirFS(staticDir))
	if err != nil {
		return nil, err
	}
	renderer, err := ui.NewWithAssets(static.URL)
	if err != nil {
		return nil, err
	}
	recallCtx, cancelRecallChecks := context.WithCancel(context.Background())
	return &Server{
		cfg:    cfg,
		store:  store,
		assets: assetStore,
		auth:   authService,
		google: google,
		ui:     renderer,
		static: static,
		now:    time.Now,

		recallCtx:          recallCtx,
		cancelRecallChecks: cancelRecallChecks,

		readyTimeout: readyTimeout,
	}, nil
}

func (s *Server) Router() http.Handler {
	router := chi.NewRouter()
	// Metrics wraps Recoverer so recovered panics are counted as 500s.
	router.Use(middleware.SecurityHeaders, chimw.RequestID, s.metrics.Middleware, chimw.Recoverer, http.NewCrossOriginProtection().Handler)
	router.Handle("/static/*", s.static)
	// Browsers also request these icons directly, before reading the page head.
	for _, name := range []string{"favicon.ico", "apple-touch-icon.png"} {
		icon := s.static.icon(name)
		router.Get("/"+name, icon)
		router.Head("/"+name, icon)
	}
	router.Get("/health", func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "text/plain; charset=utf-8")
		response.WriteHeader(http.StatusOK)
		_, _ = response.Write([]byte("ok"))
	})
	router.Get("/ready", s.ready)
	router.Get("/login", s.loginPage)
	router.Post("/login", s.devLogin)
	router.Get("/api/auth/google", s.oauthStart)
	router.Get("/api/auth/google/callback", s.oauthCallback)
	router.Group(func(router chi.Router) {
		router.Use(middleware.RequireAuth(s.auth, s.cfg.SecureCookies()))
		router.Post("/logout", s.logout)
		router.Get("/", s.dashboard)
		router.Get("/records", s.allRecords)
		router.Get("/records/export.csv", s.globalCSV)
		router.Get("/records/export.xlsx", s.globalXLSX)
		router.Get("/vehicles/archived", s.archivedVehicles)
		router.Get("/vehicles/new", s.newVehicle)
		router.Post("/vehicles/vin-decode", s.decodeVIN)
		// Older replicas must reject new forms instead of silently discarding
		// coverage fields. Keep earlier routes for already-open forms.
		router.Post("/coverage/v2/vehicles", s.createVehicle)
		router.Post("/coverage/v2/vehicles/{vehicleID}", s.updateVehicle)
		router.Post("/coverage/vehicles", s.createVehicle)
		router.Post("/coverage/vehicles/{vehicleID}", s.updateVehicle)
		router.Post("/coverage/vehicles/{vehicleID}/records", s.createRecord)
		router.Post("/coverage/records/{recordID}", s.updateRecord)
		router.Post("/scenic/vehicles", s.createVehicle)
		router.Post("/scenic/vehicles/{vehicleID}", s.updateVehicle)
		router.Post("/scenic/vehicles/{vehicleID}/records", s.createRecord)
		router.Post("/scenic/records/{recordID}", s.updateRecord)
		router.Post("/vehicles", s.createVehicle)
		router.Get("/vehicles/{vehicleID}", s.vehicle)
		router.Get("/vehicles/{vehicleID}/edit", s.editVehicle)
		router.Post("/vehicles/{vehicleID}", s.updateVehicle)
		router.Post("/vehicles/{vehicleID}/select", s.selectVehicle)
		router.Get("/costs", s.householdCosts)
		router.Post("/vehicles/{vehicleID}/archive", s.setVehicleArchived(repository.Store.ArchiveVehicle))
		router.Post("/vehicles/{vehicleID}/restore", s.setVehicleArchived(repository.Store.RestoreVehicle))
		router.Post("/vehicles/{vehicleID}/odometer", s.addOdometerReading)
		router.Get("/vehicles/{vehicleID}/photo", s.vehiclePhoto)
		router.Get("/vehicles/{vehicleID}/records/new", s.newRecord)
		router.Post("/vehicles/{vehicleID}/records", s.createRecord)
		router.Get("/vehicles/{vehicleID}/export.csv", s.vehicleCSV)
		router.Get("/vehicles/{vehicleID}/export.xlsx", s.vehicleXLSX)
		router.Get("/vehicles/{vehicleID}/history", s.vehicleHistory)
		router.Get("/vehicles/{vehicleID}/history/print", s.vehicleHistoryPrint)
		router.Get("/vehicles/{vehicleID}/reminders", s.remindersPage)
		router.Post("/vehicles/{vehicleID}/reminders", s.upsertReminder)
		router.Post("/vehicles/{vehicleID}/reminders/{reminderID}/snooze", s.snoozeReminder)
		router.Post("/vehicles/{vehicleID}/reminders/{reminderID}/delete", s.deleteReminder)
		router.Post("/vehicles/{vehicleID}/recalls/{campaign}/dismiss", s.dismissRecall)
		router.Post("/vehicles/{vehicleID}/recalls/{campaign}/restore", s.restoreRecall)
		router.Get("/records/{recordID}", s.record)
		router.Get("/records/{recordID}/edit", s.editRecord)
		router.Post("/records/{recordID}", s.updateRecord)
		router.Post("/records/{recordID}/delete", s.deleteRecord)
		router.Post("/records/{recordID}/attachments", s.addAttachments)
		router.Get("/attachments/{attachmentID}", s.attachment)
		router.Post("/attachments/{attachmentID}/delete", s.deleteAttachment)
		router.Post("/service-types", s.createServiceType)
	})
	return router
}
