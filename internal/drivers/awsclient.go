package drivers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"cwcloud-api/internal/adapters/cache"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// awsEnv is AWS_<name>, or AWS_STRATEGY_<name> when it's empty. ok is false when none is set.
func awsEnv(name string) (v string, ok bool) {
	if v, ok = os.LookupEnv("AWS_" + name); ok && py.IsNotEmpty(v) {
		return v, true
	}
	switch name { // spelled out so that the names can be searched
	case "ACCESS_KEY_ID":
		return os.LookupEnv("AWS_STRATEGY_ACCESS_KEY_ID")
	default:
		return os.LookupEnv("AWS_STRATEGY_SECRET_ACCESS_KEY")
	}
}

func awsSettings(region string) []setting {
	id, okID := awsEnv("ACCESS_KEY_ID")
	secret, okSecret := awsEnv("SECRET_ACCESS_KEY")
	return []setting{{"aws:accessKey", id, okID}, {"aws:secretKey", secret, okSecret}, value("aws:region", region)}
}

// awsConfig is the configuration of the clients. The region is empty for the global
// services. Without any key, the default chain of AWS is used.
func awsConfig(ctx context.Context, region string) (aws.Config, error) {
	if region == "" {
		region = py.EnvOr("AWS_DEFAULT_REGION", "us-east-1")
	}
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(region), awsconfig.WithRetryMode(aws.RetryModeStandard), awsconfig.WithRetryMaxAttempts(10),
	}
	id, okID := awsEnv("ACCESS_KEY_ID")
	secret, okSecret := awsEnv("SECRET_ACCESS_KEY")
	if okID != okSecret {
		return aws.Config{}, errors.New("partial AWS credentials")
	}
	if okID {
		opts = append(opts, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(id, secret, "")))
	}
	return awsconfig.LoadDefaultConfig(ctx, opts...)
}

func iamClient(ctx context.Context) (*iam.Client, error) {
	c, err := awsConfig(ctx, "")
	return iam.NewFromConfig(c), err
}

// awsResourceName is the real name of the bucket or of the registry: pulumi adds a
// suffix to it. It's "" when it doesn't exist.
type awsResourceName func(ctx context.Context, name, region string) (string, error)

func awsBucketName(ctx context.Context, name, region string) (string, error) {
	c, err := awsConfig(ctx, region)
	if err != nil {
		return "", err
	}
	res, err := s3.NewFromConfig(c).ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		return "", err
	}
	for _, b := range res.Buckets {
		if n := aws.ToString(b.Name); strings.HasPrefix(n, name) {
			return n, nil
		}
	}
	return "", nil
}

func awsRegistryName(ctx context.Context, name, region string) (string, error) {
	c, err := awsConfig(ctx, region)
	if err != nil {
		return "", err
	}
	res, err := ecr.NewFromConfig(c).DescribeRepositories(ctx, &ecr.DescribeRepositoriesInput{})
	if err != nil {
		return "", err
	}
	for _, r := range res.Repositories {
		if n := aws.ToString(r.RepositoryName); strings.HasPrefix(n, name) {
			return n, nil
		}
	}
	return "", nil
}

func awsAccount(ctx context.Context, region string) (string, error) {
	c, err := awsConfig(ctx, region)
	if err != nil {
		return "", err
	}
	res, err := sts.NewFromConfig(c).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", err
	}
	return aws.ToString(res.Account), nil
}

// The spaces of "arn: aws", "ecr: ..." and "tag: Name" come from the former
// implementation. AWS refuses such documents, so that the creation of a bucket or of a
// registry ends with an error; they're kept until this feature is fixed and tested as a whole.
const (
	arnPrefix     = "arn: aws:"
	nameTagFilter = "tag: Name"
)

type (
	policy struct {
		Version   string
		Statement []statement
	}
	statement struct {
		Sid, Effect string
		Action      any
		Resource    string
	}
)

func fullAccess(service, resource string, actions ...string) policy {
	return policy{"2012-10-17", []statement{
		{"VisualEditor0", "Allow", actions, "*"},
		{"VisualEditor1", "Allow", service + ":*", resource},
	}}
}

func bucketPolicy(_ context.Context, bucket, _ string) (policy, error) {
	return fullAccess("s3", arnPrefix+"s3:::"+bucket+"/*",
		"s3:ListStorageLensConfigurations", "s3:ListAccessPointsForObjectLambda", "s3:GetAccessPoint", "s3:PutAccountPublicAccessBlock",
		"s3:GetAccountPublicAccessBlock", "s3:ListAllMyBuckets", "s3:ListAccessPoints", "s3:PutAccessPointPublicAccessBlock", "s3:ListJobs",
		"s3:PutStorageLensConfiguration", "s3:ListMultiRegionAccessPoints", "s3:CreateJob"), nil
}

func registryPolicy(ctx context.Context, registry, region string) (policy, error) {
	account, err := awsAccount(ctx, region)
	return fullAccess("ecr", arnPrefix+"ecr:"+region+":"+account+":repository/"+registry,
		"ecr: GetRegistryPolicy", "ecr: CreateRepository", "ecr: DescribeRegistry", "ecr: DescribePullThroughCacheRules", "ecr: GetAuthorizationToken",
		"ecr: PutRegistryScanningConfiguration", "ecr: CreatePullThroughCacheRule", "ecr: DeletePullThroughCacheRule", "ecr: PutRegistryPolicy",
		"ecr: GetRegistryScanningConfiguration", "ecr: BatchImportUpstreamImage", "ecr: DeleteRegistryPolicy", "ecr: PutReplicationConfiguration"), err
}

// createAWSUser creates the user of a bucket or of a registry, with its key and its policy.
func createAWSUser(ctx context.Context, name, region string, realName awsResourceName, newPolicy func(ctx context.Context, name, region string) (policy, error)) (id, secret string, err error) {
	c, err := iamClient(ctx)
	if err != nil {
		return "", "", err
	}
	user := aws.String("user-" + name)
	if _, err := c.CreateUser(ctx, &iam.CreateUserInput{UserName: user}); err != nil {
		return "", "", err
	}
	if id, secret, err = createAWSKey(ctx, c, user); err != nil {
		return "", "", err
	}
	resource, err := realName(ctx, name, region)
	if err != nil {
		return "", "", err
	}
	if resource == "" {
		return "", "", fmt.Errorf("the resource %s doesn't exist on AWS", name)
	}
	document, err := newPolicy(ctx, resource, region)
	if err != nil {
		return "", "", err
	}
	created, err := c.CreatePolicy(ctx, &iam.CreatePolicyInput{PolicyName: &resource, PolicyDocument: aws.String(py.MustDumps(document))})
	if err != nil {
		logger.Errorf(ctx, "[AwsDriver][create policy] unexpected exception: e = %v", err)
		return "", "", err
	}
	_, err = c.AttachUserPolicy(ctx, &iam.AttachUserPolicyInput{UserName: user, PolicyArn: created.Policy.Arn})
	return id, secret, err
}

func createAWSKey(ctx context.Context, c *iam.Client, user *string) (id, secret string, err error) {
	res, err := c.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: user})
	if err != nil {
		return "", "", err
	}
	return aws.ToString(res.AccessKey.AccessKeyId), aws.ToString(res.AccessKey.SecretAccessKey), nil
}

func deleteAWSKey(ctx context.Context, c *iam.Client, user, key *string) error {
	if py.IsEmpty(key) {
		return errors.New("the access key to delete is unknown")
	}
	_, err := c.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{UserName: user, AccessKeyId: key})
	return err
}

// renewAWSKey replaces the key of the user of a bucket or of a registry.
func renewAWSKey(ctx context.Context, name string, oldKey *string) (py.Dict, error) {
	c, err := iamClient(ctx)
	if err != nil {
		return nil, err
	}
	user := aws.String("user-" + name)
	if err := deleteAWSKey(ctx, c, user, oldKey); err != nil {
		return nil, err
	}
	id, secret, err := createAWSKey(ctx, c, user)
	if err != nil {
		return nil, err
	}
	return py.Dict{"access_key": id, "secret_key": secret}, nil
}

// deleteAWSUser deletes the user of a bucket or of a registry. The policy has the real
// name of the resource, kept in the cache for a day.
func deleteAWSUser(ctx context.Context, name, region, cacheKey string, key *string) error {
	account, err := awsAccount(ctx, region)
	if err != nil {
		return err
	}
	resource, err := cache.Default().Get(ctx, cacheKey)
	if err != nil {
		return err
	}
	if resource == "" {
		resource = "None"
	}
	c, err := iamClient(ctx)
	if err != nil {
		return err
	}
	user := aws.String("user-" + name)
	if _, err := c.DetachUserPolicy(ctx, &iam.DetachUserPolicyInput{UserName: user, PolicyArn: aws.String(arnPrefix + "iam::" + account + ":policy/" + resource)}); err != nil {
		return err
	}
	if err := deleteAWSKey(ctx, c, user, key); err != nil {
		return err
	}
	_, err = c.DeleteUser(ctx, &iam.DeleteUserInput{UserName: user})
	return err
}
