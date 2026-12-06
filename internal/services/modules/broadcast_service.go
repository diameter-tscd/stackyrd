package modules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/infrastructure"
	"stackyrd/pkg/interfaces"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/registry"
	"stackyrd/pkg/request"
	"stackyrd/pkg/response"
	"stackyrd/pkg/utils"

	"github.com/labstack/echo/v4"
)

type SimpleStreamGenerator struct {
	streamID    string
	broadcaster *utils.EventBroadcaster
	running     bool
	mu          sync.Mutex
	stopChan    chan struct{}
}

func NewSimpleStreamGenerator(streamID string, broadcaster *utils.EventBroadcaster) *SimpleStreamGenerator {
	return &SimpleStreamGenerator{
		streamID:    streamID,
		broadcaster: broadcaster,
		stopChan:    make(chan struct{}),
	}
}

func (sg *SimpleStreamGenerator) Start() {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	if sg.running {
		return
	}
	// Fresh channel every start so a previously stopped generator can restart.
	sg.stopChan = make(chan struct{})
	sg.running = true
	go utils.GoSafe(nil, sg.generateEvents)
}

func (sg *SimpleStreamGenerator) Stop() {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	if !sg.running {
		return
	}
	sg.running = false
	// Safe under the lock: only one caller can reach the close.
	close(sg.stopChan)
}

func (sg *SimpleStreamGenerator) IsRunning() bool {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	return sg.running
}

func (sg *SimpleStreamGenerator) generateEvents() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	if sg.streamID == "dashboard-logs" {
		<-sg.stopChan
		return
	}

	events := []struct {
		Type    string
		Message string
		Data    map[string]any
	}{
		{"demo_notification", "Service H notification", map[string]any{"priority": "low"}},
		{"demo_metric", "Metric update", map[string]any{"value": 42}},
		{"demo_alert", "System alert", map[string]any{"level": "info"}},
		{"demo_update", "Data updated", map[string]any{"records": 100}},
	}

	i := 0
	for {
		select {
		case <-sg.stopChan:
			return
		case <-ticker.C:
			event := events[i%len(events)]
			i++

			data := make(map[string]any, len(event.Data)+2)
			for k, v := range event.Data {
				data[k] = v
			}
			data["timestamp"] = time.Now().Unix()
			data["service"] = "service_h"
			data["demo_id"] = i

			sg.broadcaster.Broadcast(sg.streamID, event.Type, event.Message, data)
		}
	}
}

type BroadcastService struct {
	enabled     bool
	broadcaster *utils.EventBroadcaster
	streams     map[string]*SimpleStreamGenerator
	streamsMu   sync.Mutex
	logger      *logger.Logger
}

func NewBroadcastService(enabled bool, logger *logger.Logger) *BroadcastService {
	service := &BroadcastService{
		enabled:     enabled,
		broadcaster: utils.NewEventBroadcaster(),
		streams:     make(map[string]*SimpleStreamGenerator),
		logger:      logger,
	}
	utils.SetDashboardBroadcaster(service.broadcaster)

	if enabled {
		logger.Info("Broadcast Service starting - broadcasting made easy!")
		service.startDemoStreams()
		logger.Info("Broadcast Service ready!")
	}

	return service
}

func (s *BroadcastService) Name() string     { return "Broadcast Service" }
func (s *BroadcastService) WireName() string { return "broadcast-service" }
func (s *BroadcastService) Enabled() bool    { return s.enabled }
func (s *BroadcastService) Get() any         { return s }
func (s *BroadcastService) Endpoints() []string {
	return []string{"/events/stream/{stream_id}", "/events/broadcast", "/events/streams"}
}

func (s *BroadcastService) RegisterRoutes(g *echo.Group) {
	events := g.Group("/events")
	events.GET("/stream/:stream_id", s.streamEvents)
	events.POST("/broadcast", s.broadcastEvent)
	events.GET("/streams", s.getActiveStreams)
	events.POST("/stream/:stream_id/start", s.startStream)
	events.POST("/stream/:stream_id/stop", s.stopStream)
}

func (s *BroadcastService) streamEvents(c echo.Context) error {
	streamID := c.Param("stream_id")
	if streamID == "dashboard-logs" {
		if !infrastructure.IsMCPAuthenticated(c) {
			s.logger.Warn("Unauthorized dashboard-logs stream attempt", "ip", c.RealIP(), "path", c.Request().URL.Path)
			return c.JSON(http.StatusUnauthorized, map[string]any{"error": "Unauthorized: valid MCP token required (Authorization: Bearer <token> or X-MCP-Token or ?token=<token>)"})
		}
	}
	client := s.broadcaster.Subscribe(streamID)
	defer s.broadcaster.Unsubscribe(client.ID)

	c.Response().Header().Set("Content-Type", "text/event-stream")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().Header().Set("Access-Control-Allow-Origin", "*")

	// SSE responses outlive the server-wide WriteTimeout.
	_ = http.NewResponseController(c.Response()).SetWriteDeadline(time.Time{})

	c.Response().WriteHeader(http.StatusOK)

	if streamID == "dashboard-logs" {
		initialLog := map[string]any{
			"timestamp": time.Now().Format(time.RFC3339),
			"level":     "info",
			"message":   "Connected to stream: " + streamID,
			"source":    "broadcast_service",
		}
		if err := s.sendLogEntry(c, initialLog); err != nil {
			s.logger.Error("Failed to send initial SSE event", err)
			return nil
		}
	} else {
		initialEvent := utils.EventData{
			ID:        "connected",
			Type:      "connection",
			Message:   "Connected to stream: " + streamID,
			Data:      map[string]any{"stream_id": streamID, "service": "broadcast_service"},
			Timestamp: time.Now().Unix(),
			StreamID:  streamID,
		}
		if err := s.sendSSEEvent(c, initialEvent); err != nil {
			s.logger.Error("Failed to send initial SSE event", err)
			return nil
		}
	}

	for {
		select {
		case event, ok := <-client.Channel:
			if !ok {
				return nil
			}
			if streamID == "dashboard-logs" {
				logEntry := map[string]any{
					"timestamp": event.Data["timestamp"],
					"level":     event.Data["level"],
					"message":   event.Message,
					"source":    event.Data["source"],
				}
				if logEntry["timestamp"] == nil {
					logEntry["timestamp"] = time.Now().Format(time.RFC3339)
				}
				if logEntry["level"] == nil {
					logEntry["level"] = event.Type
				}
				if err := s.sendLogEntry(c, logEntry); err != nil {
					return nil
				}
			} else {
				if err := s.sendSSEEvent(c, event); err != nil {
					return nil
				}
			}
		case <-c.Request().Context().Done():
			return nil
		}
	}
}

func (s *BroadcastService) broadcastEvent(c echo.Context) error {
	type BroadcastRequest struct {
		StreamID string         `json:"stream_id,omitempty"`
		Type     string         `json:"type" validate:"required"`
		Message  string         `json:"message" validate:"required"`
		Data     map[string]any `json:"data,omitempty"`
	}

	var req BroadcastRequest
	if err := request.Bind(c, &req); err != nil {
		return response.BadRequest(c, "Invalid request body")
	}

	if req.Type == "" || req.Message == "" {
		return response.BadRequest(c, "Type and message are required")
	}

	if req.StreamID == "" {
		s.broadcaster.BroadcastToAll(req.Type, req.Message, req.Data)
		return response.Success(c, nil, "Event broadcasted to all streams")
	} else {
		s.broadcaster.Broadcast(req.StreamID, req.Type, req.Message, req.Data)
		return response.Success(c, nil, fmt.Sprintf("Event broadcasted to stream: %s", req.StreamID))
	}
}

func (s *BroadcastService) getActiveStreams(c echo.Context) error {
	activeStreams := s.broadcaster.GetActiveStreams()
	totalClients := s.broadcaster.GetTotalClients()
	streamCount := s.broadcaster.GetStreamCount()

	streamInfo := make(map[string]any)
	for streamID, clientCount := range activeStreams {
		streamInfo[streamID] = map[string]any{
			"clients": clientCount,
			"active":  true,
		}
	}

	result := map[string]any{
		"streams":       streamInfo,
		"total_clients": totalClients,
		"stream_count":  streamCount,
		"service":       "broadcast_service",
	}

	return response.Success(c, result, "Active streams retrieved")
}

func (s *BroadcastService) startStream(c echo.Context) error {
	streamID := c.Param("stream_id")

	s.streamsMu.Lock()
	generator, exists := s.streams[streamID]
	if !exists {
		generator = NewSimpleStreamGenerator(streamID, s.broadcaster)
		s.streams[streamID] = generator
	}
	generator.Start()
	s.streamsMu.Unlock()

	if exists {
		return response.Success(c, nil, fmt.Sprintf("Stream '%s' restarted", streamID))
	}
	return response.Created(c, nil, fmt.Sprintf("Stream '%s' created and started", streamID))
}

func (s *BroadcastService) stopStream(c echo.Context) error {
	streamID := c.Param("stream_id")

	s.streamsMu.Lock()
	generator, exists := s.streams[streamID]
	if !exists {
		s.streamsMu.Unlock()
		return response.NotFound(c, fmt.Sprintf("Stream '%s' not found", streamID))
	}
	generator.Stop()
	delete(s.streams, streamID)
	s.streamsMu.Unlock()

	return response.Success(c, nil, fmt.Sprintf("Stream '%s' stopped and removed", streamID))
}

var sseBufPool = sync.Pool{
	New: func() any {
		return &bytes.Buffer{}
	},
}

func (s *BroadcastService) sendSSEEvent(c echo.Context, event utils.EventData) error {
	buf, ok := sseBufPool.Get().(*bytes.Buffer)
	if !ok || buf == nil {
		buf = &bytes.Buffer{}
	}
	buf.Reset()
	defer sseBufPool.Put(buf)

	if err := json.NewEncoder(buf).Encode(event); err != nil {
		return err
	}

	_, err := fmt.Fprintf(c.Response().Writer, "data: %s\n\n", strings.TrimRight(buf.String(), "\n"))
	if err != nil {
		return err
	}

	if flusher, ok := c.Response().Writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

func (s *BroadcastService) sendLogEntry(c echo.Context, entry map[string]any) error {
	buf, ok := sseBufPool.Get().(*bytes.Buffer)
	if !ok || buf == nil {
		buf = &bytes.Buffer{}
	}
	buf.Reset()
	defer sseBufPool.Put(buf)

	if err := json.NewEncoder(buf).Encode(entry); err != nil {
		return err
	}

	_, err := fmt.Fprintf(c.Response().Writer, "data: %s\n\n", strings.TrimRight(buf.String(), "\n"))
	if err != nil {
		return err
	}

	if flusher, ok := c.Response().Writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

func (s *BroadcastService) startDemoStreams() {
	streams := []string{"demo-notifications", "demo-metrics", "demo-alerts", "dashboard-logs"}

	for _, streamID := range streams {
		generator := NewSimpleStreamGenerator(streamID, s.broadcaster)
		s.streams[streamID] = generator
		generator.Start()
	}
}
func init() {
	registry.RegisterService("broadcast_service", func(config *config.Config, logger *logger.Logger) interfaces.Service {
		return NewBroadcastService(config.Services.IsEnabled("broadcast_service"), logger)
	})
}
