package drivers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"

	"cwcloud-api/internal/py"
)

// awsServer answers S3, ECR, IAM, STS and EC2, and refuses what AWS refuses. It returns
// the actions which it received, and the last policy.
func awsServer(t *testing.T, refused string) (actions *[]string, document *string) {
	actions, document = &[]string{}, new(string)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(b))
		action := form.Get("Action")
		if target := r.Header.Get("X-Amz-Target"); target != "" {
			action = target[strings.LastIndex(target, ".")+1:]
		}
		if action == "" {
			action = "ListBuckets"
		}
		*actions = append(*actions, action)
		fail := func(code string) {
			w.WriteHeader(400)
			_, _ = fmt.Fprintf(w, "<ErrorResponse><Error><Type>Sender</Type><Code>%s</Code><Message>m</Message></Error></ErrorResponse>", code)
		}
		if action == refused {
			fail("AccessDenied")
			return
		}
		result := ""
		switch action {
		case "ListBuckets":
			if r.URL.Query().Get("continuation-token") == "" {
				_, _ = io.WriteString(w, "<ListAllMyBucketsResult><Buckets><Bucket><Name>data-x10-aaaaaaa</Name></Bucket></Buckets><ContinuationToken>2</ContinuationToken></ListAllMyBucketsResult>")
				return
			}
			_, _ = io.WriteString(w, "<ListAllMyBucketsResult><Buckets><Bucket><Name>data-x1-0123abc</Name></Bucket></Buckets></ListAllMyBucketsResult>")
			return
		case "DescribeRepositories":
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			if !strings.Contains(string(b), "nextToken") {
				_, _ = io.WriteString(w, `{"repositories":[{"repositoryName":"data-x10-aaaaaaa"}],"nextToken":"2"}`)
				return
			}
			_, _ = io.WriteString(w, `{"repositories":[{"repositoryName":"data-x1-0123abc"}]}`)
			return
		case "DeleteRepository":
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_, _ = io.WriteString(w, `{}`)
			return
		case "DescribeInstances":
			if form.Get("Filter.1.Name") == "tag:Name" && form.Get("Filter.1.Value.1") == "web-x1" {
				_, _ = io.WriteString(w, "<DescribeInstancesResponse><reservationSet><item><instancesSet><item><instanceId>i-1</instanceId><instanceState><code>16</code><name>running</name></instanceState></item></instancesSet></item></reservationSet></DescribeInstancesResponse>")
				return
			}
			fail("InvalidParameterValue")
			return
		case "GetCallerIdentity":
			result = "<Account>123456789012</Account>"
		case "CreateAccessKey":
			result = "<AccessKey><UserName>u</UserName><AccessKeyId>AK</AccessKeyId><Status>Active</Status><SecretAccessKey>SK</SecretAccessKey></AccessKey>"
		case "CreatePolicy":
			*document = form.Get("PolicyDocument")
			result = "<Policy><Arn>arn:aws:iam::123456789012:policy/" + form.Get("PolicyName") + "</Arn></Policy>"
		case "ListAttachedUserPolicies":
			if form.Get("UserName") != "user-data-x1" {
				fail("NoSuchEntity")
				return
			}
			result = "<AttachedPolicies><member><PolicyName>data-x1-0123abc</PolicyName><PolicyArn>arn:aws:iam::123456789012:policy/data-x1-0123abc</PolicyArn></member><member><PolicyName>ReadOnlyAccess</PolicyName><PolicyArn>arn:aws:iam::aws:policy/ReadOnlyAccess</PolicyArn></member></AttachedPolicies>"
		case "ListAccessKeys":
			result = "<AccessKeyMetadata><member><AccessKeyId>AK</AccessKeyId></member></AccessKeyMetadata>"
		}
		_, _ = fmt.Fprintf(w, "<%[1]sResponse><%[1]sResult>%[2]s</%[1]sResult></%[1]sResponse>", action, result)
	}))
	t.Cleanup(s.Close)
	for k, v := range map[string]string{"AWS_ENDPOINT_URL": s.URL, "AWS_ACCESS_KEY_ID": "ak", "AWS_SECRET_ACCESS_KEY": "sk"} {
		t.Setenv(k, v)
	}
	return actions, document
}

func TestAWSKeys(t *testing.T) {
	cloudEnv(t)
	ctx := context.Background()
	apply = func(context.Context, stackRun, ...optup.Option) (py.Dict, error) {
		return py.Dict{"endpoint": "r.example/data-x1-0123abc"}, nil
	}
	valid := regexp.MustCompile(`^(s3|ecr):[A-Za-z]+$`)
	for _, c := range []struct {
		name, endpoint string
		create         func(context.Context, string, string, string, string) (py.Dict, error)
		resources      []string
	}{
		{"bucket", "data-x1-0123abc.s3.eu-west-1.amazonaws.com/", amazon{}.CreateBucket, []string{"arn:aws:s3:::data-x1-0123abc", "arn:aws:s3:::data-x1-0123abc/*"}},
		{"registry", "r.example/data-x1-0123abc", amazon{}.CreateRegistry, []string{"*", "arn:aws:ecr:eu-west-1:123456789012:repository/data-x1-0123abc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, document := awsServer(t, "")
			got, err := c.create(ctx, "a@b.c", "data-x1", "eu-west-1", "private")
			if err != nil || got["endpoint"] != c.endpoint || got["access_key"] != "AK" || got["secret_key"] != "SK" {
				t.Fatalf("%v, %v", got, err)
			}
			var p policy
			if err := json.Unmarshal([]byte(*document), &p); err != nil {
				t.Fatal(err)
			}
			var resources []string
			for _, s := range p.Statement {
				resources = append(resources, s.Resource)
				for _, a := range s.Action {
					if !valid.MatchString(a) || s.Resource == "*" && a != "ecr:GetAuthorizationToken" {
						t.Errorf("%s on %s", a, s.Resource)
					}
				}
			}
			if !slices.Equal(resources, c.resources) {
				t.Errorf("resources %q, want %q", resources, c.resources)
			}

			// the user and its key don't stay after a refusal
			for _, refused := range []string{"CreatePolicy", "AttachUserPolicy"} {
				actions, _ := awsServer(t, refused)
				if _, err := c.create(ctx, "a@b.c", "data-x1", "eu-west-1", "private"); err == nil || !slices.Contains(*actions, "DeleteAccessKey") || !slices.Contains(*actions, "DeleteUser") {
					t.Errorf("%s: %v, %q", refused, err, *actions)
				}
			}
		})
	}
}

func TestDeleteAWSUser(t *testing.T) {
	actions, _ := awsServer(t, "")
	if err := deleteAWSUser(context.Background(), "data-x1"); err != nil {
		t.Fatal(err)
	}
	// the policy of AWS is detached, not deleted
	if want := []string{"ListAttachedUserPolicies", "DetachUserPolicy", "DeletePolicy", "DetachUserPolicy", "ListAccessKeys", "DeleteAccessKey", "DeleteUser"}; !slices.Equal(*actions, want) {
		t.Errorf("%q, want %q", *actions, want)
	}
	if err := deleteAWSUser(context.Background(), "unknown"); err != nil {
		t.Error(err)
	}
}

func TestAWSMachine(t *testing.T) {
	awsServer(t, "")
	vm, err := amazon{}.GetVirtualMachine(context.Background(), "eu-west-1", "a", "web-x1")
	if err != nil || vm["id"] != "i-1" || vm["state"] != "running" {
		t.Errorf("%v, %v", vm, err)
	}
}
