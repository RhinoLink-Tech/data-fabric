package controller

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/service"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
)

type DataSourceController struct {
	service          service.DataSourceService
	validator        *validator.Validate
	connectionTester savedSourceConnectionTester
}

type Response struct {
	Success       bool        `json:"success"`
	Data          interface{} `json:"data,omitempty"`
	Error         *ErrorInfo  `json:"error,omitempty"`
	Message       string      `json:"message,omitempty"`
	CorrelationID string      `json:"correlationId"`
}

type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type DataSourceResponse struct {
	ID             string                    `json:"id"`
	Name           string                    `json:"name"`
	Type           model.DatabaseType        `json:"type"`
	Config         *DataSourceConfigResponse `json:"config,omitempty"`
	Status         model.DataSourceStatus    `json:"status"`
	OwnerID        string                    `json:"ownerId,omitempty"`
	TenantID       string                    `json:"tenantId,omitempty"`
	SharedReadOnly bool                      `json:"sharedReadOnly"`
	CreatedAt      time.Time                 `json:"created_at"`
	UpdatedAt      time.Time                 `json:"updated_at"`
}

type DataSourceConfigResponse struct {
	Host            string                 `json:"host"`
	Port            int                    `json:"port"`
	Database        string                 `json:"database"`
	Schema          string                 `json:"schema,omitempty"`
	Username        string                 `json:"username"`
	SSL             bool                   `json:"ssl"`
	SSLMode         string                 `json:"sslMode,omitempty"`
	SSLRootCert     string                 `json:"sslRootCert,omitempty"`
	Timeout         int                    `json:"timeout"`
	MaxPoolSize     int                    `json:"maxPoolSize"`
	IdleTimeout     int                    `json:"idleTimeout"`
	MaxLifetime     int                    `json:"maxLifetime"`
	Timezone        string                 `json:"timezone"`
	AdditionalProps map[string]interface{} `json:"additionalProps,omitempty"`
}

type DataSourceListResponse struct {
	DataSources []*DataSourceResponse `json:"dataSources"`
	Total       int64                 `json:"total"`
	Limit       int                   `json:"limit"`
	Offset      int                   `json:"offset"`
}

// mayInspectConnectionDetails keeps shared catalogue entries discoverable
// without disclosing their operator's network topology or account metadata to
// ordinary users. Admins (and auth-disabled trusted local mode) retain the
// management view.
func mayInspectConnectionDetails(dataSource *model.DataSource, caller *security.Caller) bool {
	return dataSource == nil || !dataSource.SharedReadOnly || caller == nil || caller.IsAdmin()
}

func toDataSourceResponse(dataSource *model.DataSource, caller *security.Caller) *DataSourceResponse {
	if dataSource == nil {
		return nil
	}
	response := &DataSourceResponse{
		ID:             dataSource.ID,
		Name:           dataSource.Name,
		Type:           dataSource.Type,
		Status:         dataSource.Status,
		SharedReadOnly: dataSource.SharedReadOnly,
		CreatedAt:      dataSource.CreatedAt,
		UpdatedAt:      dataSource.UpdatedAt,
	}
	if !mayInspectConnectionDetails(dataSource, caller) {
		return response
	}
	config := dataSource.Config
	response.OwnerID = dataSource.OwnerID
	response.TenantID = dataSource.TenantID
	response.Config = &DataSourceConfigResponse{
		Host:            model.PublicDataSourceHost(config.Host),
		Port:            config.Port,
		Database:        config.Database,
		Schema:          config.Schema,
		Username:        config.Username,
		SSL:             config.SSL,
		SSLMode:         config.SSLMode,
		SSLRootCert:     config.SSLRootCert,
		Timeout:         config.Timeout,
		MaxPoolSize:     config.MaxPoolSize,
		IdleTimeout:     config.IdleTimeout,
		MaxLifetime:     config.MaxLifetime,
		Timezone:        config.Timezone,
		AdditionalProps: redactDataSourceProperties(config.AdditionalProps),
	}
	return response
}

func toDataSourceListResponse(result *service.ListDataSourcesResponse, caller *security.Caller) DataSourceListResponse {
	if result == nil {
		return DataSourceListResponse{}
	}
	dataSources := make([]*DataSourceResponse, 0, len(result.DataSources))
	for _, dataSource := range result.DataSources {
		dataSources = append(dataSources, toDataSourceResponse(dataSource, caller))
	}
	return DataSourceListResponse{
		DataSources: dataSources,
		Total:       result.Total,
		Limit:       result.Limit,
		Offset:      result.Offset,
	}
}

func redactDataSourceProperties(properties map[string]interface{}) map[string]interface{} {
	if properties == nil {
		return nil
	}
	safe := make(map[string]interface{}, len(properties))
	for key, value := range properties {
		if model.IsSensitiveDataSourceProperty(key) {
			continue
		}
		safe[key] = redactNestedProperties(value)
	}
	return safe
}

func redactNestedProperties(value interface{}) interface{} {
	switch value := value.(type) {
	case map[string]interface{}:
		return redactDataSourceProperties(value)
	case map[string]string:
		safe := make(map[string]interface{}, len(value))
		for key, item := range value {
			if !model.IsSensitiveDataSourceProperty(key) {
				safe[key] = item
			}
		}
		return safe
	case []interface{}:
		safe := make([]interface{}, len(value))
		for i, item := range value {
			safe[i] = redactNestedProperties(item)
		}
		return safe
	default:
		return value
	}
}

func NewDataSourceController(service service.DataSourceService) *DataSourceController {
	return &DataSourceController{
		service:   service,
		validator: validator.New(),
	}
}

// savedSourceConnectionTester uses the same validation and egress-aware probe as
// the existing stateless test endpoint.
type savedSourceConnectionTester interface {
	IsSupportedDataSourceType(model.DatabaseType) bool
	ValidateDataSourceConfiguration(*model.DataSourceConfig, model.DatabaseType) error
	CheckDataSourceConnectivity(context.Context, *model.DataSourceConfig, model.DatabaseType) (*database.HealthCheckResult, error)
}

// SetConnectionTester enables testing unsaved edits to a stored source.
func (dc *DataSourceController) SetConnectionTester(tester savedSourceConnectionTester) {
	dc.connectionTester = tester
}

func samePublicProperties(a, b map[string]interface{}) bool {
	left, right := redactDataSourceProperties(a), redactDataSourceProperties(b)
	return (len(left) == 0 && len(right) == 0) || reflect.DeepEqual(left, right)
}

// TestEditedDataSourceConnection tests a source configuration without saving it.
// The source type and transport endpoint remain fixed so a caller cannot use
// retained credentials against a different host or altered transport settings.
func (dc *DataSourceController) TestEditedDataSourceConnection(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		dc.sendError(c, http.StatusBadRequest, "MISSING_ID", "Data source ID is required")
		return
	}
	var config model.DataSourceConfig
	if err := c.ShouldBindJSON(&config); err != nil {
		dc.sendError(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	caller := security.CallerFromGin(c)
	source, err := dc.service.GetDataSource(c.Request.Context(), caller, id)
	if err != nil {
		dc.mapDataSourceError(c, caller, err, "TEST_FAILED", "Failed to test data source")
		return
	}
	if !caller.CanWrite(source) {
		dc.mapDataSourceError(c, caller, security.ErrDataSourceAccessDenied, "TEST_FAILED", "Failed to test data source")
		return
	}
	if dc.connectionTester == nil {
		dc.sendError(c, http.StatusServiceUnavailable, "TEST_UNAVAILABLE", "Connection test is unavailable")
		return
	}
	effective := service.PreserveDataSourceSecrets(source.Config, config)
	// The management DTO does not return these server-controlled TLS fields.
	if (config.TLSServerName != "" && config.TLSServerName != source.Config.TLSServerName) ||
		(config.TLSCA != "" && config.TLSCA != source.Config.TLSCA) {
		dc.sendError(c, http.StatusBadRequest, "TEST_ENDPOINT_CHANGED", "Cannot change transport settings during a retained-credential test.")
		return
	}
	effective.TLSServerName = source.Config.TLSServerName
	effective.TLSCA = source.Config.TLSCA
	// Non-secret properties can include endpoint or transport settings, so the
	// saved-credential probe permits only changes to ordinary database settings.
	if effective.Host != source.Config.Host || effective.Port != source.Config.Port ||
		effective.Timezone != source.Config.Timezone ||
		((source.Type != model.DatabaseTypeMySQL && source.Type != model.DatabaseTypePostgreSQL) &&
			(effective.Database != source.Config.Database || effective.Schema != source.Config.Schema)) ||
		effective.Username != source.Config.Username || effective.SSL != source.Config.SSL ||
		effective.SSLMode != source.Config.SSLMode || effective.SSLRootCert != source.Config.SSLRootCert ||
		!samePublicProperties(effective.AdditionalProps, source.Config.AdditionalProps) {
		dc.sendError(c, http.StatusBadRequest, "TEST_ENDPOINT_CHANGED", "To test changed connection or transport settings, enter complete credentials and use a new-source connection test.")
		return
	}
	if !dc.connectionTester.IsSupportedDataSourceType(source.Type) {
		dc.sendError(c, http.StatusBadRequest, "INVALID_TYPE", "Unsupported data source type")
		return
	}
	if err := dc.connectionTester.ValidateDataSourceConfiguration(&effective, source.Type); err != nil {
		dc.sendError(c, http.StatusBadRequest, "INVALID_CONFIG", "Invalid data source configuration")
		return
	}
	result, err := dc.connectionTester.CheckDataSourceConnectivity(c.Request.Context(), &effective, source.Type)
	if err != nil {
		dc.sendError(c, http.StatusInternalServerError, "CONNECTION_TEST_FAILED", "Failed to test connection; check the source settings and server logs")
		return
	}
	if result == nil {
		dc.sendError(c, http.StatusInternalServerError, "CONNECTION_TEST_FAILED", "Connection test returned no result")
		return
	}
	// Do not reflect driver-provided version strings or diagnostic fields from
	// an endpoint that may echo retained credentials.
	safeResult := map[string]interface{}{"status": result.Status, "latency": result.Latency, "checkedAt": result.CheckedAt}
	c.JSON(http.StatusOK, Response{Success: true, Data: safeResult, CorrelationID: dc.getCorrelationID(c)})
}

// datasourceAccessDeniedMessage is the single response body non-admin callers
// get for both missing and forbidden data sources (#9): identical bytes mean
// no existence oracle.
const datasourceAccessDeniedMessage = "You do not have access to this data source"

// mapDataSourceError writes the HTTP response for a failed data-source
// operation (#9): non-admin callers get one uniform 403 for missing and
// forbidden IDs, admins keep the distinct 404. internalCode/internalMsg are
// used for unexpected failures.
func (dc *DataSourceController) mapDataSourceError(c *gin.Context, caller *security.Caller, err error, internalCode, internalMsg string) {
	hideExistence := caller != nil && !caller.IsAdmin()
	switch {
	case errors.Is(err, service.ErrDataSourceNotFound):
		if hideExistence {
			dc.sendError(c, http.StatusForbidden, "DATASOURCE_ACCESS_DENIED", datasourceAccessDeniedMessage)
			return
		}
		dc.sendError(c, http.StatusNotFound, "DATASOURCE_NOT_FOUND", "Data source not found")
	case errors.Is(err, security.ErrDataSourceAccessDenied):
		if hideExistence {
			dc.sendError(c, http.StatusForbidden, "DATASOURCE_ACCESS_DENIED", datasourceAccessDeniedMessage)
			return
		}
		dc.sendError(c, http.StatusInternalServerError, internalCode, internalMsg)
	case errors.Is(err, service.ErrDataSourceExists):
		appErr := utils.NewConflictError("data source", "Data source with this name already exists")
		dc.sendError(c, utils.GetErrorStatus(appErr), appErr.Code, appErr.Message)
	case errors.Is(err, service.ErrInvalidUUID):
		dc.sendError(c, http.StatusBadRequest, "INVALID_ID", "Invalid data source ID format")
	default:
		dc.sendError(c, http.StatusInternalServerError, internalCode, internalMsg)
	}
}

// CreateDataSource godoc
// @Summary Create a new data source
// @Description Creates a new data source with the provided configuration
// @Tags datasources
// @Accept json
// @Produce json
// @Param request body service.CreateDataSourceRequest true "Create data source request"
// @Success 201 {object} Response{data=DataSourceResponse}
// @Failure 400 {object} Response
// @Failure 409 {object} Response
// @Router /api/v1/datasources [post]
func (dc *DataSourceController) CreateDataSource(c *gin.Context) {
	var req service.CreateDataSourceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		appErr := utils.NewValidationError("Invalid request body", err.Error())
		dc.sendError(c, utils.GetErrorStatus(appErr), appErr.Code, appErr.Message)
		return
	}

	if err := dc.validator.Struct(&req); err != nil {
		appErr := utils.NewValidationError("Validation failed", err.Error())
		dc.sendError(c, utils.GetErrorStatus(appErr), appErr.Code, appErr.Message)
		return
	}

	caller := security.CallerFromGin(c)
	dataSource, err := dc.service.CreateDataSource(c.Request.Context(), caller, &req)
	if err != nil {
		if errors.Is(err, service.ErrUnsupportedDataSourceType) {
			dc.sendError(c, http.StatusBadRequest, "INVALID_TYPE", "Unsupported data source type")
			return
		}
		if errors.Is(err, service.ErrInvalidDataSourceConfig) {
			dc.sendError(c, http.StatusBadRequest, "INVALID_CONFIG", "Invalid data source configuration")
			return
		}
		if errors.Is(err, service.ErrDataSourceExists) {
			appErr := utils.NewConflictError("data source", "Data source with this name already exists")
			dc.sendError(c, utils.GetErrorStatus(appErr), appErr.Code, appErr.Message)
			return
		}
		if errors.Is(err, service.ErrSharedReadOnlyAdminRequired) {
			dc.sendError(c, http.StatusForbidden, "SHARED_READ_ONLY_ADMIN_REQUIRED", "Only an administrator can publish a shared read-only data source")
			return
		}
		appErr := utils.NewDatabaseError(err, "Failed to create data source")
		dc.sendError(c, utils.GetErrorStatus(appErr), appErr.Code, appErr.Message)
		return
	}

	c.JSON(http.StatusCreated, Response{
		Success:       true,
		Data:          toDataSourceResponse(dataSource, caller),
		CorrelationID: dc.getCorrelationID(c),
	})
}

// GetDataSource godoc
// @Summary Get a data source by ID
// @Description Retrieves a data source by its UUID
// @Tags datasources
// @Produce json
// @Param id path string true "Data source UUID"
// @Success 200 {object} Response{data=DataSourceResponse}
// @Failure 400 {object} Response
// @Failure 404 {object} Response
// @Failure 403 {object} Response
// @Router /api/v1/datasources/{id} [get]
func (dc *DataSourceController) GetDataSource(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		dc.sendError(c, http.StatusBadRequest, "MISSING_ID", "Data source ID is required")
		return
	}

	caller := security.CallerFromGin(c)
	dataSource, err := dc.service.GetDataSource(c.Request.Context(), caller, id)
	if err != nil {
		dc.mapDataSourceError(c, caller, err, "GET_FAILED", "Failed to get data source")
		return
	}

	c.JSON(http.StatusOK, Response{
		Success:       true,
		Data:          toDataSourceResponse(dataSource, caller),
		CorrelationID: dc.getCorrelationID(c),
	})
}

// ListDataSources godoc
// @Summary List data sources
// @Description Retrieves a paginated list of data sources with optional filtering
// @Tags datasources
// @Produce json
// @Param status query string false "Filter by status (active, inactive, error)"
// @Param limit query int false "Maximum number of items to return (default: 20, max: 100)"
// @Param offset query int false "Number of items to skip (default: 0)"
// @Success 200 {object} Response{data=DataSourceListResponse}
// @Router /api/v1/datasources [get]
func (dc *DataSourceController) ListDataSources(c *gin.Context) {
	req := &service.ListDataSourcesRequest{}

	// Parse query parameters
	if statusStr := c.Query("status"); statusStr != "" {
		req.Status = model.DataSourceStatus(statusStr)
	}

	if limitStr := c.Query("limit"); limitStr != "" {
		if limit, err := strconv.Atoi(limitStr); err == nil {
			req.Limit = limit
		}
	}

	if offsetStr := c.Query("offset"); offsetStr != "" {
		if offset, err := strconv.Atoi(offsetStr); err == nil {
			req.Offset = offset
		}
	}

	if err := dc.validator.Struct(req); err != nil {
		dc.sendError(c, http.StatusBadRequest, "VALIDATION_ERROR", err.Error())
		return
	}

	caller := security.CallerFromGin(c)
	response, err := dc.service.ListDataSources(c.Request.Context(), caller, req)
	if err != nil {
		dc.sendError(c, http.StatusInternalServerError, "LIST_FAILED", "Failed to list data sources")
		return
	}

	c.JSON(http.StatusOK, Response{
		Success:       true,
		Data:          toDataSourceListResponse(response, caller),
		CorrelationID: dc.getCorrelationID(c),
	})
}

// UpdateDataSource godoc
// @Summary Update a data source
// @Description Updates an existing data source
// @Tags datasources
// @Accept json
// @Produce json
// @Param id path string true "Data source UUID"
// @Param request body service.UpdateDataSourceRequest true "Update data source request"
// @Success 200 {object} Response{data=DataSourceResponse}
// @Failure 400 {object} Response
// @Failure 404 {object} Response
// @Failure 403 {object} Response
// @Router /api/v1/datasources/{id} [put]
func (dc *DataSourceController) UpdateDataSource(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		dc.sendError(c, http.StatusBadRequest, "MISSING_ID", "Data source ID is required")
		return
	}

	var req service.UpdateDataSourceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		dc.sendError(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body: "+err.Error())
		return
	}

	if err := dc.validator.Struct(&req); err != nil {
		dc.sendError(c, http.StatusBadRequest, "VALIDATION_ERROR", err.Error())
		return
	}

	caller := security.CallerFromGin(c)
	dataSource, err := dc.service.UpdateDataSource(c.Request.Context(), caller, id, &req)
	if err != nil {
		if errors.Is(err, service.ErrUnsupportedDataSourceType) {
			dc.sendError(c, http.StatusBadRequest, "INVALID_TYPE", "Unsupported data source type")
			return
		}
		if errors.Is(err, service.ErrInvalidDataSourceConfig) {
			dc.sendError(c, http.StatusBadRequest, "INVALID_CONFIG", "Invalid data source configuration")
			return
		}
		if errors.Is(err, service.ErrSharedReadOnlyAdminRequired) {
			dc.sendError(c, http.StatusForbidden, "SHARED_READ_ONLY_ADMIN_REQUIRED", "Only an administrator can publish a shared read-only data source")
			return
		}
		dc.mapDataSourceError(c, caller, err, "UPDATE_FAILED", "Failed to update data source")
		return
	}

	c.JSON(http.StatusOK, Response{
		Success:       true,
		Data:          toDataSourceResponse(dataSource, caller),
		CorrelationID: dc.getCorrelationID(c),
	})
}

// DeleteDataSource godoc
// @Summary Delete a data source
// @Description Deletes a data source by its UUID
// @Tags datasources
// @Produce json
// @Param id path string true "Data source UUID"
// @Success 200 {object} Response
// @Failure 400 {object} Response
// @Failure 404 {object} Response
// @Failure 403 {object} Response
// @Router /api/v1/datasources/{id} [delete]
func (dc *DataSourceController) DeleteDataSource(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		dc.sendError(c, http.StatusBadRequest, "MISSING_ID", "Data source ID is required")
		return
	}

	err := dc.service.DeleteDataSource(c.Request.Context(), security.CallerFromGin(c), id)
	if err != nil {
		dc.mapDataSourceError(c, security.CallerFromGin(c), err, "DELETE_FAILED", "Failed to delete data source")
		return
	}

	c.JSON(http.StatusOK, Response{
		Success:       true,
		Message:       "Data source deleted successfully",
		CorrelationID: dc.getCorrelationID(c),
	})
}

// ActivateDataSource godoc
// @Summary Activate a data source
// @Description Sets a data source status to active
// @Tags datasources
// @Produce json
// @Param id path string true "Data source UUID"
// @Success 200 {object} Response
// @Failure 400 {object} Response
// @Failure 404 {object} Response
// @Failure 403 {object} Response
// @Router /api/v1/datasources/{id}/activate [post]
func (dc *DataSourceController) ActivateDataSource(c *gin.Context) {
	dc.changeDataSourceStatus(c, "activate", dc.service.ActivateDataSource)
}

// DeactivateDataSource godoc
// @Summary Deactivate a data source
// @Description Sets a data source status to inactive
// @Tags datasources
// @Produce json
// @Param id path string true "Data source UUID"
// @Success 200 {object} Response
// @Failure 400 {object} Response
// @Failure 404 {object} Response
// @Failure 403 {object} Response
// @Router /api/v1/datasources/{id}/deactivate [post]
func (dc *DataSourceController) DeactivateDataSource(c *gin.Context) {
	dc.changeDataSourceStatus(c, "deactivate", dc.service.DeactivateDataSource)
}

// GetDataSourceStats godoc
// @Summary Get data source statistics
// @Description Retrieves statistics about data sources
// @Tags datasources
// @Produce json
// @Success 200 {object} Response{data=service.DataSourceStatsResponse}
// @Router /api/v1/datasources/stats [get]
func (dc *DataSourceController) GetDataSourceStats(c *gin.Context) {
	stats, err := dc.service.GetDataSourceStats(c.Request.Context(), security.CallerFromGin(c))
	if err != nil {
		dc.sendError(c, http.StatusInternalServerError, "STATS_FAILED", "Failed to get data source statistics")
		return
	}

	c.JSON(http.StatusOK, Response{
		Success:       true,
		Data:          stats,
		CorrelationID: dc.getCorrelationID(c),
	})
}

// Helper methods

func (dc *DataSourceController) changeDataSourceStatus(c *gin.Context, action string, statusFunc func(ctx context.Context, caller *security.Caller, id string) error) {
	id := c.Param("id")
	if id == "" {
		dc.sendError(c, http.StatusBadRequest, "MISSING_ID", "Data source ID is required")
		return
	}

	caller := security.CallerFromGin(c)
	err := statusFunc(c.Request.Context(), caller, id)
	if err != nil {
		dc.mapDataSourceError(c, caller, err, action+"_FAILED", "Failed to "+action+" data source")
		return
	}

	c.JSON(http.StatusOK, Response{
		Success:       true,
		Message:       "Data source " + action + "d successfully",
		CorrelationID: dc.getCorrelationID(c),
	})
}

func (dc *DataSourceController) sendError(c *gin.Context, statusCode int, code, message string) {
	c.JSON(statusCode, Response{
		Success: false,
		Error: &ErrorInfo{
			Code:    code,
			Message: message,
		},
		CorrelationID: dc.getCorrelationID(c),
	})
}

func (dc *DataSourceController) getCorrelationID(c *gin.Context) string {
	if correlationID, exists := c.Get("correlation_id"); exists {
		if id, ok := correlationID.(string); ok {
			return id
		}
	}
	return ""
}
