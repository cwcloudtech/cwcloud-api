package drivers

import (
	"context"
	"net/http"
	"net/url"
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// The permissions of an API key of Scaleway are those of a whole project: a key can't be
// limited to a bucket or to a registry. Each one has its own project, so that its key
// doesn't open those of the other users:
//
//	project <name> <- policy <- application <name> <- API key
//	   └─ bucket or registry
//
// The key of the API needs the permission sets ProjectManager and IAMManager for this.
// Without them, or when there can't be more projects, the bucket or the registry is
// created without any key in the project of the API, as it was before.

var (
	scalewayBucketRights   = []string{"ObjectStorageBucketsRead", "ObjectStorageObjectsRead", "ObjectStorageObjectsWrite", "ObjectStorageObjectsDelete"}
	scalewayRegistryRights = []string{"ContainerRegistryFullAccess"}
)

// scalewayStore registers the bucket or the registry of a stack, in a project when it isn't nil.
type scalewayStore func(p *pulumi.Context, project pulumi.Input, opts ...pulumi.ResourceOption) (endpoint pulumi.StringOutput, err error)

type withEndpoint struct {
	pulumi.CustomResourceState
	Endpoint pulumi.StringOutput `pulumi:"endpoint"`
}

// organization is the one of the project of the API.
func (scaleway) organization(ctx context.Context) (string, error) {
	if id := os.Getenv("SCW_ORGANIZATION_ID"); py.IsNotEmpty(id) {
		return id, nil
	}
	p, err := scalewayREST(ctx, http.MethodGet, "/account/v3/projects/"+url.PathEscape(os.Getenv("SCW_PROJECT_ID")), nil)
	return py.AsStr(p["organization_id"]), err
}

func scalewayREST(ctx context.Context, method, path string, body any) (py.Dict, error) {
	return rest(ctx, "scaleway", method, scalewayAPI+path, map[string]string{"X-Auth-Token": os.Getenv("SCW_SECRET_KEY")}, body)
}

func (s scaleway) create(ctx context.Context, name, email string, rights []string, store scalewayStore) (py.Dict, error) {
	organization, err := s.organization(ctx)
	if err == nil {
		var out py.Dict
		if out, err = withKeys(userStack(name, email, func(p *pulumi.Context) error {
			return scalewayWithKeys(p, name, organization, rights, store)
		}, scalewaySettings()...).up(ctx)); err == nil {
			return out, nil
		}
	}
	logger.Errorf(ctx, "[ScalewayDriver] %s can't have its own project and its keys, it's created without them: %v", name, err)
	return endpointOnly(userStack(name, email, func(p *pulumi.Context) error {
		endpoint, err := store(p, nil)
		p.Export("endpoint", endpoint)
		return err
	}, scalewaySettings()...).up(ctx))
}

func scalewayWithKeys(p *pulumi.Context, name, organization string, rights []string, store scalewayStore) error {
	var project, application, policy pulumi.CustomResourceState
	description := pulumi.String("cwcloud: " + name)
	in := func() pulumi.Map {
		return pulumi.Map{"name": pulumi.String(name), "description": description, "organizationId": pulumi.String(organization)}
	}
	if err := scalewayPlugin.register(p, "scaleway:account/project:Project", name, in(), &project); err != nil {
		return err
	}
	if err := scalewayPlugin.register(p, "scaleway:iam/application:Application", name, in(), &application); err != nil {
		return err
	}
	rules := in()
	rules["applicationId"] = application.ID()
	rules["rules"] = pulumi.Array{pulumi.Map{"projectIds": pulumi.Array{project.ID()}, "permissionSetNames": strs(rights...)}}
	if err := scalewayPlugin.register(p, "scaleway:iam/policy:Policy", name, rules, &policy); err != nil {
		return err
	}
	var key struct {
		pulumi.CustomResourceState
		AccessKey pulumi.StringOutput `pulumi:"accessKey"`
		SecretKey pulumi.StringOutput `pulumi:"secretKey"`
	}
	// the S3 clients only see the default project of the key
	if err := scalewayPlugin.register(p, "scaleway:iam/apiKey:ApiKey", name, pulumi.Map{
		"applicationId": application.ID(), "defaultProjectId": project.ID(), "description": description,
	}, &key, pulumi.AdditionalSecretOutputs([]string{"secretKey"})); err != nil {
		return err
	}
	// last: nothing is stored yet when the project or the key is refused
	endpoint, err := store(p, project.ID(), pulumi.DependsOn([]pulumi.Resource{&policy, &key}))
	if err != nil {
		return err
	}
	p.Export("endpoint", endpoint)
	p.Export("access_key", key.AccessKey)
	p.Export("secret_key", key.SecretKey)
	return nil
}

func (s scaleway) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	return s.create(ctx, name, email, scalewayBucketRights, func(p *pulumi.Context, project pulumi.Input, opts ...pulumi.ResourceOption) (pulumi.StringOutput, error) {
		var b withEndpoint
		err := scalewayPlugin.register(p, "scaleway:index/objectBucket:ObjectBucket", name, fields(map[string]pulumi.Input{
			"acl": pulumi.String(bucketType), "name": pulumi.String(name), "region": pulumi.String(region), "projectId": project,
		}), &b, opts...)
		return b.Endpoint, err
	})
}

func (s scaleway) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	return s.create(ctx, name, email, scalewayRegistryRights, func(p *pulumi.Context, project pulumi.Input, opts ...pulumi.ResourceOption) (pulumi.StringOutput, error) {
		var r withEndpoint
		err := scalewayPlugin.register(p, "scaleway:index/registryNamespace:RegistryNamespace", name, fields(map[string]pulumi.Input{
			"name": pulumi.String(name), "region": pulumi.String(region), "isPublic": pulumi.Bool(registryType != "private"), "projectId": project,
		}), &r, opts...)
		return r.Endpoint, err
	})
}

func (s scaleway) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	return s.renewKey(ctx, bucketName(b), py.Val(b.AccessKey))
}

func (s scaleway) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	return s.renewKey(ctx, registryName(r), py.Val(r.AccessKey))
}

// renewKey gives a new key to the application of a bucket or of a registry, then deletes
// the former one. Those created without their own project have no application: a key
// would open the whole project of the API.
func (s scaleway) renewKey(ctx context.Context, name, oldKey string) (py.Dict, error) {
	organization, err := s.organization(ctx)
	if err != nil {
		return nil, err
	}
	application, err := s.named(ctx, "/iam/v1alpha1/applications", "applications", organization, name)
	if err != nil {
		return nil, err
	}
	project, err := s.named(ctx, "/account/v3/projects", "projects", organization, name)
	if err != nil {
		return nil, err
	}
	if application == "" || project == "" {
		return nil, errs.New(http.StatusBadRequest, "no_dedicated_credentials", "%s has no keys of its own on scaleway: create it again to have some", name)
	}
	k, err := scalewayREST(ctx, http.MethodPost, "/iam/v1alpha1/api-keys", py.Dict{
		"application_id": application, "default_project_id": project, "description": "cwcloud: " + name,
	})
	if err != nil {
		return nil, err
	}
	if oldKey != "" {
		if _, err := scalewayREST(ctx, http.MethodDelete, "/iam/v1alpha1/api-keys/"+url.PathEscape(oldKey), nil); err != nil && !isNotFound(err) {
			logger.Errorf(ctx, "[ScalewayDriver] the former key of %s can't be deleted: %v", name, err)
		}
	}
	return keys(k["access_key"], k["secret_key"])
}

// named is the id of the object which has exactly this name, "" when there's none.
func (scaleway) named(ctx context.Context, path, key, organization, name string) (string, error) {
	res, err := scalewayREST(ctx, http.MethodGet, path+"?"+url.Values{"organization_id": {organization}, "name": {name}, "page_size": {"100"}}.Encode(), nil)
	if err != nil {
		return "", err
	}
	for _, v := range py.AsList(res[key]) {
		if d := py.AsDict(v); d["name"] == name {
			return py.AsStr(d["id"]), nil
		}
	}
	return "", nil
}
