# frozen_string_literal: true

# -------------------------------------------------------------------------------
# Guardrails Policy Tests
#
# Author: Alex Freidah
#
# Each change and refusal policy.rb makes, on jobs in their JSON form, against
# the policy guardrails.yml ships, so the file and the rules are tested
# together. Needs only minitest.
# -------------------------------------------------------------------------------

require 'minitest/autorun'
require_relative '../policy'

class PolicyTest < Minitest::Test
  # --- AWS's documented example key, a credential in shape only ---
  AWS_KEY = 'AKIAIOSFODNN7EXAMPLE'

  # --- the policy the plugin ships with ---
  def setup
    @policy = Guardrails::Policy.load(File.join(__dir__, '..', 'guardrails.yml'))
  end

  # --- a job with one task built from task, where a nil drops a field ---
  def job(task, type: 'batch', meta: {}, parameterized: nil)
    { 'name' => 'lint', 'type' => type, 'meta' => meta, 'parameterized' => parameterized,
      'task' => [{ 'name' => 'golangci', 'driver' => 'container', 'timeout' => '10m' }.merge(task).compact] }.compact
  end

  # --- the codes violations gives for one task built from task ---
  def refusals(task, namespace: 'ci', **)
    @policy.violations(namespace, job(task, **)).map(&:code)
  end

  # -------------------------------------------------------------------------
  # Changes  --  Mirrored Docker Hub images and default timeouts
  # -------------------------------------------------------------------------

  # --- Docker Hub images move to the mirror; other registries stay ---
  def test_mirrors_docker_hub_images
    {
      'golang:1.27' => 'registry.internal:5000/library/golang:1.27',
      'golangci/golangci-lint:v2.1' => 'registry.internal:5000/golangci/golangci-lint:v2.1',
      'docker.io/library/ruby:3.4' => 'registry.internal:5000/library/ruby:3.4',
      'docker.io/ruby:3.4' => 'registry.internal:5000/library/ruby:3.4',
      'ghcr.io/afreidah/tool:1.0' => 'ghcr.io/afreidah/tool:1.0',
      'registry.internal:5000/library/golang:1.27' => 'registry.internal:5000/library/golang:1.27',
      'localhost/tool:1.0' => 'localhost/tool:1.0',
    }.each do |image, want|
      ops = @policy.changes('ci', job({ 'config' => { 'image' => image } })).map(&:op)
      got = ops.find { |op| op['path'] == '/task/0/config/image' }

      assert_equal want, got ? got['value'] : image
    end
  end

  # --- a task without a timeout gets ci's default; one with a timeout keeps it ---
  def test_defaults_timeouts
    j = job({})
    j['task'] << { 'name' => 'vet', 'driver' => 'container' }

    ops = @policy.changes('ci', j).map(&:op)

    assert_equal [{ 'op' => 'add', 'path' => '/task/1/timeout', 'value' => '30m' }], ops
  end

  # --- no default timeout for a service, or in a namespace the policy does not list ---
  def test_timeout_default_scoped
    untimed = { 'timeout' => nil }

    assert_empty @policy.changes('ci', job(untimed, type: 'service'))
    assert_empty @policy.changes('default', job(untimed))
  end

  # --- each change carries a note naming its task ---
  def test_changes_have_notes
    notes = @policy.changes('ci', job({ 'config' => { 'image' => 'golang:1.27' } })).map(&:note)

    assert_equal ['task golangci pulls golang:1.27 through registry.internal:5000'], notes
  end

  # -------------------------------------------------------------------------
  # Violations  --  Repositories, credentials, pinned images, private networks
  # -------------------------------------------------------------------------

  # --- a well-formed job is allowed ---
  def test_allows_clean_job
    task = {
      'config' => { 'image' => 'golangci/golangci-lint:v2.1', 'args' => %w(run ./...) },
      'env' => { 'CI' => 'true' },
      'source' => { 'type' => 'git', 'repository' => 'https://github.com/afreidah/vagabond.git' },
      'network' => { 'internet' => true, 'private' => false },
    }

    assert_empty refusals(task)
  end

  # --- ci checks out only the allowed repositories; other namespaces anything ---
  def test_source_repository
    foreign = { 'source' => { 'type' => 'git', 'repository' => 'https://github.com/someone/else.git' } }

    assert_equal ['source-repository'], refusals(foreign)
    assert_empty refusals(foreign, namespace: 'default')
  end

  # --- credentials in env or config are refused wherever they sit ---
  def test_credentials
    [
      { 'env' => { 'AWS_ACCESS_KEY_ID' => AWS_KEY } },
      { 'config' => { 'args' => ['--token', "ghp_#{'a' * 36}"] } },
      { 'env' => { 'TOKEN' => "glpat-#{'b' * 20}" } },
      { 'env' => { 'KEY' => "-----BEGIN OPENSSH PRIVATE KEY-----\nabc" } },
    ].each do |task|
      assert_equal ['secret-in-job'], refusals(task, namespace: 'default'), task.inspect
    end
  end

  # --- a credential passed as secret dispatch metadata is meant to be there ---
  def test_secret_metadata_allowed
    task = { 'env' => { 'AWS_ACCESS_KEY_ID' => AWS_KEY } }
    secret = { 'meta' => [{ 'name' => 'key', 'secret' => true }] }

    assert_empty refusals(task, meta: { 'key' => AWS_KEY }, parameterized: secret)
    assert_equal ['secret-in-job'], refusals(task, meta: { 'key' => AWS_KEY },
                                                   parameterized: { 'meta' => [{ 'name' => 'key' }] })
  end

  # --- an image is pinned by a version tag or a digest ---
  def test_pinned_images
    {
      'golang' => ['image-unpinned'],
      'golang:latest' => ['image-unpinned'],
      'localhost:5000/tool' => ['image-unpinned'],
      'golang:1.27' => [],
      'localhost:5000/tool:1.0' => [],
      "golang@sha256:#{'0' * 64}" => [],
    }.each do |image, want|
      assert_equal want, refusals({ 'config' => { 'image' => image } }, namespace: 'default'), image
    end
  end

  # --- ci tasks may not reach private networks; other namespaces may ---
  def test_private_network
    private = { 'network' => { 'private' => true } }

    assert_equal ['private-network'], refusals(private)
    assert_empty refusals(private, namespace: 'default')
  end

  # -------------------------------------------------------------------------
  # Secrets  --  What each namespace may fetch
  # -------------------------------------------------------------------------

  # --- ci reads the registry secret; another path, or another namespace, reads nothing ---
  def test_secrets
    assert_equal({ 'username' => 'ci-bot', 'token' => 'demo-registry-token' }, @policy.secret('ci', 'ci/registry'))
    assert_nil @policy.secret('ci', 'ci/other')
    assert_nil @policy.secret('default', 'ci/registry')
  end

  # --- a value the file holds as a number is answered as text ---
  def test_secret_values_are_strings
    secrets = { 'ci/port' => { 'port' => 5432 } }
    policy = Guardrails::Policy.new({ 'namespaces' => { 'ci' => { 'secrets' => secrets } } })

    assert_equal({ 'port' => '5432' }, policy.secret('ci', 'ci/port'))
  end
end
