// Package models holds the database entities (the tables are created by the Flyway
// migrations of src/migrations). A nullable column is a pointer: nil is the SQL NULL.
package models

// Access is a row of the access table.
type Access struct {
	ID         int64   `db:"id,pk" json:"id"`
	UserID     *int64  `db:"user_id" json:"user_id"`
	ObjectID   *int64  `db:"object_id" json:"object_id"`
	AccessStr  *string `db:"access_str" json:"access_str"`
	ObjectType *string `db:"object_type" json:"object_type"`
	CreatedAt  *string `db:"created_at" json:"created_at"`
	OwnerID    *int64  `db:"owner_id" json:"owner_id"`
}

// TableName is the SQL table.
func (Access) TableName() string { return `"access"` }

// ApiKeys is a row of the api_keys table.
type ApiKeys struct {
	ID             int64   `db:"id,pk" json:"id"`
	Name           *string `db:"name" json:"name"`
	ExpirationDate *string `db:"expiration_date" json:"expiration_date"`
	AccessKey      *string `db:"access_key" json:"access_key"`
	SecretKey      *string `db:"secret_key" json:"secret_key"`
	UserID         int64   `db:"user_id" json:"user_id"`
	CreatedAt      *string `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (ApiKeys) TableName() string { return `"api_keys"` }

// AuditLog is a row of the audit_log table.
type AuditLog struct {
	ID        UUID   `db:"id,pk" json:"id"`
	UserID    *int64 `db:"user_id" json:"user_id"`
	Action    string `db:"action" json:"action"`
	Data      JSON   `db:"data" json:"data"`
	CreatedAt Time   `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (AuditLog) TableName() string { return `"audit_log"` }

// Bucket is a row of the bucket table.
type Bucket struct {
	ID           int64   `db:"id,pk" json:"id"`
	Hash         *string `db:"hash" json:"hash"`
	Name         *string `db:"name" json:"name"`
	Type         *string `db:"type" json:"type"`
	CreatedAt    *string `db:"created_at" json:"created_at"`
	AccessKey    *string `db:"access_key" json:"access_key"`
	SecretKey    *string `db:"secret_key" json:"secret_key"`
	BucketUserID *string `db:"bucket_user_id" json:"bucket_user_id"`
	Endpoint     *string `db:"endpoint" json:"endpoint"`
	Status       *string `db:"status" json:"status"`
	UserID       *int64  `db:"user_id" json:"user_id"`
	Region       *string `db:"region" json:"region"`
	Provider     *string `db:"provider" json:"provider"`
}

// TableName is the SQL table.
func (Bucket) TableName() string { return `"bucket"` }

// Cluster is a row of the k8s_cluster table.
type Cluster struct {
	ID               int64  `db:"id,pk" json:"id"`
	Name             string `db:"name" json:"name"`
	KubeconfigFileID int64  `db:"kubeconfig_file_id" json:"kubeconfig_file_id"`
	Version          string `db:"version" json:"version"`
	Platform         string `db:"platform" json:"platform"`
	CreatedAt        string `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (Cluster) TableName() string { return `"k8s_cluster"` }

// ContactForm is a row of the contact_form table.
type ContactForm struct {
	ID            UUID    `db:"id,pk" json:"id"`
	UserID        int64   `db:"user_id" json:"user_id"`
	MailFrom      string  `db:"mail_from" json:"mail_from"`
	MailTo        string  `db:"mail_to" json:"mail_to"`
	Name          string  `db:"name" json:"name"`
	Hash          *string `db:"hash" json:"hash"`
	CopyrightName *string `db:"copyright_name" json:"copyright_name"`
	LogoURL       *string `db:"logo_url" json:"logo_url"`
	TrustedIps    *string `db:"trusted_ips" json:"trusted_ips"`
	SupportTicket bool    `db:"support_ticket" json:"support_ticket"`
	CreatedAt     *string `db:"created_at" json:"created_at"`
	UpdatedAt     *string `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (ContactForm) TableName() string { return `"contact_form"` }

// Data is a row of the data table.
type Data struct {
	ID                UUID `db:"id,pk" json:"id"`
	DeviceID          UUID `db:"device_id" json:"device_id"`
	NormalizedContent JSON `db:"normalized_content" json:"normalized_content"`
	CreatedAt         Time `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (Data) TableName() string { return `"data"` }

// Deployment is a row of the k8s_deployment table.
type Deployment struct {
	ID          int64   `db:"id,pk" json:"id"`
	Name        string  `db:"name" json:"name"`
	Description *string `db:"description" json:"description"`
	Hash        string  `db:"hash" json:"hash"`
	ClusterID   int64   `db:"cluster_id" json:"cluster_id"`
	ProjectID   int64   `db:"project_id" json:"project_id"`
	EnvID       int64   `db:"env_id" json:"env_id"`
	UserID      int64   `db:"user_id" json:"user_id"`
	CreatedAt   string  `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (Deployment) TableName() string { return `"k8s_deployment"` }

// Device is a row of the device table.
type Device struct {
	ID           UUID   `db:"id,pk" json:"id"`
	TypeobjectID UUID   `db:"typeobject_id" json:"typeobject_id"`
	Username     string `db:"username" json:"username"`
	Active       bool   `db:"active" json:"active"`
}

// TableName is the SQL table.
func (Device) TableName() string { return `"device"` }

// Environment is a row of the environment table.
type Environment struct {
	ID                  int64   `db:"id,pk" json:"id"`
	Name                *string `db:"name" json:"name"`
	Path                *string `db:"path" json:"path"`
	Description         *string `db:"description" json:"description"`
	IsPrivate           *bool   `db:"is_private" json:"is_private"`
	LogoURL             *string `db:"logo_url" json:"logo_url"`
	CreatedAt           *string `db:"created_at" json:"created_at"`
	EnvironmentTemplate *string `db:"environment_template" json:"environment_template"`
	DocTemplate         *string `db:"doc_template" json:"doc_template"`
	Roles               *string `db:"roles" json:"roles"`
	ExternalRoles       *string `db:"external_roles" json:"external_roles"`
	Type                string  `db:"type" json:"type"`
	Subdomains          *string `db:"subdomains" json:"subdomains"`
	Args                JSON    `db:"args" json:"args"`
}

// TableName is the SQL table.
func (Environment) TableName() string { return `"environment"` }

// FunctionEntity is a row of the faas_function table.
type FunctionEntity struct {
	ID          UUID  `db:"id,pk" json:"id"`
	IsPublic    bool  `db:"is_public" json:"is_public"`
	IsProtected bool  `db:"is_protected" json:"is_protected"`
	Content     JSON  `db:"content" json:"content"`
	CreatedAt   Time  `db:"created_at" json:"created_at"`
	UpdatedAt   Time  `db:"updated_at" json:"updated_at"`
	OwnerID     int64 `db:"owner_id" json:"owner_id"`
}

// TableName is the SQL table.
func (FunctionEntity) TableName() string { return `"faas_function"` }

// Instance is a row of the instance table.
type Instance struct {
	ID               int64   `db:"id,pk" json:"id"`
	Hash             *string `db:"hash" json:"hash"`
	Name             *string `db:"name" json:"name"`
	Type             *string `db:"type" json:"type"`
	CreatedAt        *string `db:"created_at" json:"created_at"`
	UserID           *int64  `db:"user_id" json:"user_id"`
	EnvironmentID    *int64  `db:"environment_id" json:"environment_id"`
	ProjectID        *int64  `db:"project_id" json:"project_id"`
	Region           *string `db:"region" json:"region"`
	Zone             *string `db:"zone" json:"zone"`
	Provider         *string `db:"provider" json:"provider"`
	Status           *string `db:"status" json:"status"`
	IPAddress        *string `db:"ip_address" json:"ip_address"`
	ModificationDate *string `db:"modification_date" json:"modification_date"`
	RootDNSZone      *string `db:"root_dns_zone" json:"root_dns_zone"`
	IsProtected      bool    `db:"is_protected" json:"is_protected"`
}

// TableName is the SQL table.
func (Instance) TableName() string { return `"instance"` }

// InvocationEntity is a row of the faas_invocation table.
type InvocationEntity struct {
	ID        UUID   `db:"id,pk" json:"id"`
	Content   JSON   `db:"content" json:"content"`
	InvokerID *int64 `db:"invoker_id" json:"invoker_id"`
	CreatedAt Time   `db:"created_at" json:"created_at"`
	UpdatedAt Time   `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (InvocationEntity) TableName() string { return `"faas_invocation"` }

// InvocationExecutionTraceEntity is a row of the faas_execution_trace table.
type InvocationExecutionTraceEntity struct {
	ID           UUID   `db:"id,pk" json:"id"`
	InvocationID UUID   `db:"invocation_id" json:"invocation_id"`
	Content      JSON   `db:"content" json:"content"`
	InvokerID    *int64 `db:"invoker_id" json:"invoker_id"`
	CreatedAt    Time   `db:"created_at" json:"created_at"`
	UpdatedAt    Time   `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (InvocationExecutionTraceEntity) TableName() string { return `"faas_execution_trace"` }

// IpAddress is a row of the ip_address table.
type IpAddress struct {
	ID        UUID   `db:"id,pk" json:"id"`
	IP        string `db:"ip" json:"ip"`
	Data      JSON   `db:"data" json:"data"`
	CreatedAt Time   `db:"created_at" json:"created_at"`
	UpdatedAt Time   `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (IpAddress) TableName() string { return `"ip_address"` }

// IpAddressUser is a row of the ip_address_user table.
type IpAddressUser struct {
	ID        UUID   `db:"id,pk" json:"id"`
	IP        string `db:"ip" json:"ip"`
	UserID    int64  `db:"user_id" json:"user_id"`
	Data      JSON   `db:"data" json:"data"`
	CreatedAt Time   `db:"created_at" json:"created_at"`
	UpdatedAt Time   `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (IpAddressUser) TableName() string { return `"ip_address_user"` }

// KubeConfigFile is a row of the k8s_kubeconfig_files table.
type KubeConfigFile struct {
	ID        int64  `db:"id,pk" json:"id"`
	Content   []byte `db:"content" json:"content"`
	CreatedAt string `db:"created_at" json:"created_at"`
	OwnerID   int64  `db:"owner_id" json:"owner_id"`
}

// TableName is the SQL table.
func (KubeConfigFile) TableName() string { return `"k8s_kubeconfig_files"` }

// Mfa is a row of the mfa table.
type Mfa struct {
	ID      int64   `db:"id,pk" json:"id"`
	OTPCode *string `db:"otp_code" json:"otp_code"`
	Type    *string `db:"type" json:"type"`
	UserID  *int64  `db:"user_id" json:"user_id"`
	Name    *string `db:"name" json:"name"`
}

// TableName is the SQL table.
func (Mfa) TableName() string { return `"mfa"` }

// Monitor is a row of the monitor table.
type Monitor struct {
	ID               UUID    `db:"id,pk" json:"id"`
	UserID           int64   `db:"user_id" json:"user_id"`
	Type             string  `db:"type" json:"type"`
	Name             string  `db:"name" json:"name"`
	Hash             *string `db:"hash" json:"hash"`
	Family           *string `db:"family" json:"family"`
	URL              string  `db:"url" json:"url"`
	Method           *string `db:"method" json:"method"`
	Body             *string `db:"body" json:"body"`
	ExpectedHTTPCode *string `db:"expected_http_code" json:"expected_http_code"`
	ExpectedContain  *string `db:"expected_contain" json:"expected_contain"`
	Timeout          *int64  `db:"timeout" json:"timeout"`
	Username         *string `db:"username" json:"username"`
	Password         *string `db:"password" json:"password"`
	Headers          JSON    `db:"headers" json:"headers"`
	CreatedAt        string  `db:"created_at" json:"created_at"`
	UpdatedAt        string  `db:"updated_at" json:"updated_at"`
	Status           *string `db:"status" json:"status"`
	ResponseTime     *string `db:"response_time" json:"response_time"`
	Callbacks        JSON    `db:"callbacks" json:"callbacks"`
	CheckTLS         *bool   `db:"check_tls" json:"check_tls"`
	Level            *string `db:"level" json:"level"`
}

// TableName is the SQL table.
func (Monitor) TableName() string { return `"monitor"` }

// NumericData is a row of the numeric_data table.
type NumericData struct {
	ID        UUID    `db:"id,pk" json:"id"`
	DataID    UUID    `db:"data_id" json:"data_id"`
	DeviceID  UUID    `db:"device_id" json:"device_id"`
	Key       string  `db:"key" json:"key"`
	Value     float64 `db:"value" json:"value"`
	CreatedAt Time    `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (NumericData) TableName() string { return `"numeric_data"` }

// ObjectType is a row of the object_type table.
type ObjectType struct {
	ID        UUID  `db:"id,pk" json:"id"`
	UserID    int64 `db:"user_id" json:"user_id"`
	Content   JSON  `db:"content" json:"content"`
	CreatedAt Date  `db:"created_at" json:"created_at"`
	UpdatedAt Date  `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (ObjectType) TableName() string { return `"object_type"` }

// Project is a row of the project table.
type Project struct {
	ID          int64   `db:"id,pk" json:"id"`
	Name        *string `db:"name" json:"name"`
	URL         *string `db:"url" json:"url"`
	GitUsername *string `db:"git_username" json:"git_username"`
	AccessToken *string `db:"access_token" json:"access_token"`
	GitlabHost  *string `db:"gitlab_host" json:"gitlab_host"`
	NamespaceID *string `db:"namespace_id" json:"namespace_id"`
	CreatedAt   *string `db:"created_at" json:"created_at"`
	Userid      *int64  `db:"userid" json:"userid"`
	Type        string  `db:"type" json:"type"`
}

// TableName is the SQL table.
func (Project) TableName() string { return `"project"` }

// Registry is a row of the registry table.
type Registry struct {
	ID        int64   `db:"id,pk" json:"id"`
	Hash      *string `db:"hash" json:"hash"`
	Name      *string `db:"name" json:"name"`
	Type      *string `db:"type" json:"type"`
	CreatedAt *string `db:"created_at" json:"created_at"`
	AccessKey *string `db:"access_key" json:"access_key"`
	SecretKey *string `db:"secret_key" json:"secret_key"`
	Status    *string `db:"status" json:"status"`
	Endpoint  *string `db:"endpoint" json:"endpoint"`
	UserID    *int64  `db:"user_id" json:"user_id"`
	Region    *string `db:"region" json:"region"`
	Provider  *string `db:"provider" json:"provider"`
}

// TableName is the SQL table.
func (Registry) TableName() string { return `"registry"` }

// StorageKV is a row of the storage_kv table.
type StorageKV struct {
	ID         UUID   `db:"id,pk" json:"id"`
	StorageKey string `db:"storage_key" json:"storage_key"`
	UserID     int64  `db:"user_id" json:"user_id"`
	Payload    JSON   `db:"payload" json:"payload"`
	CreatedAt  Time   `db:"created_at" json:"created_at"`
	UpdatedAt  Time   `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (StorageKV) TableName() string { return `"storage_kv"` }

// StringData is a row of the string_data table.
type StringData struct {
	ID        UUID   `db:"id,pk" json:"id"`
	DataID    UUID   `db:"data_id" json:"data_id"`
	DeviceID  UUID   `db:"device_id" json:"device_id"`
	Key       string `db:"key" json:"key"`
	Value     string `db:"value" json:"value"`
	CreatedAt Time   `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (StringData) TableName() string { return `"string_data"` }

// SupportTicket is a row of the support_ticket table.
type SupportTicket struct {
	ID              int64   `db:"id,pk" json:"id"`
	Severity        *string `db:"severity" json:"severity"`
	Status          *string `db:"status" json:"status"`
	UserID          *int64  `db:"user_id" json:"user_id"`
	SelectedProduct *string `db:"selected_product" json:"selected_product"`
	Subject         *string `db:"subject" json:"subject"`
	Message         *string `db:"message" json:"message"`
	CreatedAt       *string `db:"created_at" json:"created_at"`
	LastUpdate      *string `db:"last_update" json:"last_update"`
	GitlabIssueID   *int64  `db:"gitlab_issue_id" json:"gitlab_issue_id"`
}

// TableName is the SQL table.
func (SupportTicket) TableName() string { return `"support_ticket"` }

// SupportTicketAttachment is a row of the support_ticket_attachment table.
type SupportTicketAttachment struct {
	ID              int64   `db:"id,pk" json:"id"`
	StorageKey      string  `db:"storage_key" json:"storage_key"`
	MimeType        string  `db:"mime_type" json:"mime_type"`
	Name            string  `db:"name" json:"name"`
	SupportTicketID int64   `db:"support_ticket_id" json:"support_ticket_id"`
	UserID          *int64  `db:"user_id" json:"user_id"`
	CreatedAt       *string `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (SupportTicketAttachment) TableName() string { return `"support_ticket_attachment"` }

// SupportTicketLog is a row of the support_change_status_log table.
type SupportTicketLog struct {
	ID           int64   `db:"id,pk" json:"id"`
	Status       *string `db:"status" json:"status"`
	IsAdmin      *bool   `db:"is_admin" json:"is_admin"`
	TicketID     *int64  `db:"ticket_id" json:"ticket_id"`
	Message      *string `db:"message" json:"message"`
	CreationDate *string `db:"creation_date" json:"creation_date"`
	ChangeDate   *string `db:"change_date" json:"change_date"`
	UserID       *int64  `db:"user_id" json:"user_id"`
}

// TableName is the SQL table.
func (SupportTicketLog) TableName() string { return `"support_change_status_log"` }

// TriggerEntity is a row of the faas_trigger table.
type TriggerEntity struct {
	ID        UUID   `db:"id,pk" json:"id"`
	OwnerID   int64  `db:"owner_id" json:"owner_id"`
	Content   JSON   `db:"content" json:"content"`
	Kind      string `db:"kind" json:"kind"`
	CreatedAt Time   `db:"created_at" json:"created_at"`
	UpdatedAt Time   `db:"updated_at" json:"updated_at"`
}

// TableName is the SQL table.
func (TriggerEntity) TableName() string { return `"faas_trigger"` }

// User is a row of the user table.
type User struct {
	ID                 int64   `db:"id,pk" json:"id"`
	Email              *string `db:"email" json:"email"`
	EnabledFeatures    JSON    `db:"enabled_features" json:"enabled_features"`
	RegistrationNumber *string `db:"registration_number" json:"registration_number"`
	Address            *string `db:"address" json:"address"`
	CompanyName        *string `db:"company_name" json:"company_name"`
	ContactInfo        *string `db:"contact_info" json:"contact_info"`
	Password           *string `db:"password" json:"password"`
	IsAdmin            *bool   `db:"is_admin" json:"is_admin"`
	Confirmed          *bool   `db:"confirmed" json:"confirmed"`
	CreatedAt          *string `db:"created_at" json:"created_at"`
}

// TableName is the SQL table.
func (User) TableName() string { return `"user"` }
