package drivers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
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

var pulumiSuffix = regexp.MustCompile(`^-[0-9a-f]{7}$`)

// isNamed tells whether a resource made by pulumi has this name: data-x1 isn't data-x10.
func isNamed(resource, name string) bool {
	suffix, ok := strings.CutPrefix(resource, name)
	return ok && (suffix == "" || pulumiSuffix.MatchString(suffix))
}

func awsBucketName(ctx context.Context, name, region string) (string, error) {
	c, err := awsConfig(ctx, region)
	if err != nil {
		return "", err
	}
	pages := s3.NewListBucketsPaginator(s3.NewFromConfig(c), &s3.ListBucketsInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return "", err
		}
		for _, b := range page.Buckets {
			if n := aws.ToString(b.Name); isNamed(n, name) {
				return n, nil
			}
		}
	}
	return "", nil
}

func awsRegistryName(ctx context.Context, name, region string) (string, error) {
	c, err := awsConfig(ctx, region)
	if err != nil {
		return "", err
	}
	pages := ecr.NewDescribeRepositoriesPaginator(ecr.NewFromConfig(c), &ecr.DescribeRepositoriesInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return "", err
		}
		for _, r := range page.Repositories {
			if n := aws.ToString(r.RepositoryName); isNamed(n, name) {
				return n, nil
			}
		}
	}
	return "", nil
}

func deleteAWSRepository(ctx context.Context, name, region string) error {
	repository, err := awsRegistryName(ctx, name, region)
	if err != nil || repository == "" {
		return err
	}
	c, err := awsConfig(ctx, region)
	if err != nil {
		return err
	}
	_, err = ecr.NewFromConfig(c).DeleteRepository(ctx, &ecr.DeleteRepositoryInput{RepositoryName: &repository, Force: true})
	return err
}

// DockerLogin asks ECR for a password with the key of the registry: ECR only has
// passwords of 12 hours.
func (amazon) DockerLogin(ctx context.Context, r *models.Registry) (DockerLogin, error) {
	if py.IsEmpty(r.AccessKey) || py.IsEmpty(r.SecretKey) {
		return DockerLogin{}, errRenewRegistry
	}
	c, err := awsConfig(ctx, py.Val(r.Region))
	if err != nil {
		return DockerLogin{}, err
	}
	c.Credentials = credentials.NewStaticCredentialsProvider(*r.AccessKey, *r.SecretKey, "")
	res, err := ecr.NewFromConfig(c).GetAuthorizationToken(ctx, &ecr.GetAuthorizationTokenInput{})
	if err != nil {
		return DockerLogin{}, err
	}
	if len(res.AuthorizationData) == 0 {
		return DockerLogin{}, errors.New("ECR didn't return any password")
	}
	data := res.AuthorizationData[0]
	token, err := base64.StdEncoding.DecodeString(aws.ToString(data.AuthorizationToken))
	if err != nil {
		return DockerLogin{}, errors.New("invalid password of ECR")
	}
	user, password, ok := strings.Cut(string(token), ":")
	if !ok {
		return DockerLogin{}, errors.New("invalid password of ECR")
	}
	// the endpoint is the only repository that the key opens
	return DockerLogin{Username: user, Password: password, ExpiresAt: data.ExpiresAt, Image: py.Val(r.Endpoint) + ":latest"}, nil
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

type (
	policy struct {
		Version   string
		Statement []statement
	}
	statement struct {
		Sid, Effect string
		Action      []string
		Resource    string
	}
)

// bucketPolicy only opens the bucket: its key is given to a user, who must not reach the
// other buckets, nor the settings of the account.
func bucketPolicy(_ context.Context, bucket, _ string) (policy, error) {
	arn := "arn:aws:s3:::" + bucket
	return policy{"2012-10-17", []statement{
		{"Bucket", "Allow", []string{"s3:GetBucketLocation", "s3:ListBucket", "s3:ListBucketMultipartUploads"}, arn},
		{"Objects", "Allow", []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"}, arn + "/*"},
	}}, nil
}

// registryPolicy opens the repository to docker: only the login has no resource of its own.
func registryPolicy(ctx context.Context, registry, region string) (policy, error) {
	account, err := awsAccount(ctx, region)
	return policy{"2012-10-17", []statement{
		{"Login", "Allow", []string{"ecr:GetAuthorizationToken"}, "*"},
		{"Images", "Allow", []string{
			"ecr:BatchCheckLayerAvailability", "ecr:BatchDeleteImage", "ecr:BatchGetImage", "ecr:CompleteLayerUpload", "ecr:DescribeImages",
			"ecr:GetDownloadUrlForLayer", "ecr:InitiateLayerUpload", "ecr:ListImages", "ecr:PutImage", "ecr:UploadLayerPart",
		}, "arn:aws:ecr:" + region + ":" + account + ":repository/" + registry},
	}}, err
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
	defer func() { // no key is left behind an error
		if err != nil {
			if e := deleteAWSUser(ctx, name); e != nil {
				logger.Errorf(ctx, "[AwsDriver] the user of %s can't be deleted: %v", name, e)
			}
		}
	}()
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
	if _, err = c.AttachUserPolicy(ctx, &iam.AttachUserPolicyInput{UserName: user, PolicyArn: created.Policy.Arn}); err != nil {
		if _, e := c.DeletePolicy(ctx, &iam.DeletePolicyInput{PolicyArn: created.Policy.Arn}); e != nil {
			logger.Errorf(ctx, "[AwsDriver] the policy of %s can't be deleted: %v", name, e)
		}
		return "", "", err
	}
	return id, secret, nil
}

func createAWSKey(ctx context.Context, c *iam.Client, user *string) (id, secret string, err error) {
	res, err := c.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: user})
	if err != nil {
		return "", "", err
	}
	return aws.ToString(res.AccessKey.AccessKeyId), aws.ToString(res.AccessKey.SecretAccessKey), nil
}

func deleteAWSKey(ctx context.Context, c *iam.Client, user, key *string) error {
	if py.IsEmpty(key) { // it never had any
		return nil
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
	var missing *iamtypes.NoSuchEntityException
	if errors.As(err, &missing) {
		return nil, errNoOwnKeys(name)
	}
	if err != nil {
		return nil, err
	}
	return py.Dict{"access_key": id, "secret_key": secret}, nil
}

// deleteAWSUser deletes the user of a bucket or of a registry, with its keys and its
// policy. It does nothing when there's no such user.
func deleteAWSUser(ctx context.Context, name string) error {
	c, err := iamClient(ctx)
	if err != nil {
		return err
	}
	user := aws.String("user-" + name)
	attached, err := c.ListAttachedUserPolicies(ctx, &iam.ListAttachedUserPoliciesInput{UserName: user})
	var missing *iamtypes.NoSuchEntityException
	if errors.As(err, &missing) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, p := range attached.AttachedPolicies {
		if _, err := c.DetachUserPolicy(ctx, &iam.DetachUserPolicyInput{UserName: user, PolicyArn: p.PolicyArn}); err != nil {
			return err
		}
		if isNamed(aws.ToString(p.PolicyName), name) { // not one which was attached by hand
			if _, err := c.DeletePolicy(ctx, &iam.DeletePolicyInput{PolicyArn: p.PolicyArn}); err != nil {
				return err
			}
		}
	}
	keys, err := c.ListAccessKeys(ctx, &iam.ListAccessKeysInput{UserName: user})
	if err != nil {
		return err
	}
	for _, k := range keys.AccessKeyMetadata {
		if err := deleteAWSKey(ctx, c, user, k.AccessKeyId); err != nil {
			return err
		}
	}
	_, err = c.DeleteUser(ctx, &iam.DeleteUserInput{UserName: user})
	return err
}
