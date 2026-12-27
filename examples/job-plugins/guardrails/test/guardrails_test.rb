# frozen_string_literal: true

# -------------------------------------------------------------------------------
# Guardrails Plugin Tests
#
# Author: Alex Freidah
#
# Serves the plugin on a loopback port and calls it through the generated stub,
# as vagabond server does, so the protocol, the JSON handling and the policy
# are tested together. Needs the bundle installed.
# -------------------------------------------------------------------------------

require 'minitest/autorun'
require 'stringio'
require_relative '../guardrails'

class PluginTest < Minitest::Test
  V1 = Guardrails::V1

  # --- a job the shipped policy both changes and refuses in ci ---
  UNRULY = {
    'name' => 'lint',
    'type' => 'batch',
    'task' => [{
      'name' => 'golangci',
      'driver' => 'container',
      'config' => { 'image' => 'golangci/golangci-lint:latest' },
      'source' => { 'type' => 'git', 'repository' => 'https://github.com/someone/else.git' },
    }],
  }.freeze

  # --- the plugin on a free loopback port, and a stub calling it ---
  def setup
    @log = StringIO.new
    policy = Guardrails::Policy.load(File.join(__dir__, '..', 'guardrails.yml'))

    @server = GRPC::RpcServer.new
    port = @server.add_http2_port('127.0.0.1:0', :this_port_is_insecure)
    @server.handle(Guardrails::Plugin.new(policy, Logger.new(@log)))
    @thread = Thread.new { @server.run }
    @server.wait_till_running

    @stub = V1::JobPlugin::Stub.new("127.0.0.1:#{port}", :this_channel_is_insecure)
  end

  # --- stops the server each test started ---
  def teardown
    @server.stop
    @thread.join
  end

  # --- a register call for job in namespace ci ---
  def request(job)
    V1::HookRequest.new(operation: :OPERATION_REGISTER, namespace: 'ci', caller: 'ci-runner', job: JSON.generate(job))
  end

  # --- every hook, and no operations so the server calls it for all of them ---
  def test_describe
    resp = @stub.describe(V1::DescribeRequest.new)

    assert_equal ['guardrails', Guardrails::VERSION], [resp.name, resp.version]
    assert_equal %i(HOOK_MUTATE HOOK_VALIDATE HOOK_FETCH), resp.hooks.to_a
    assert_empty resp.operations.to_a
  end

  # --- a fetch answers with the values ci may read at the path, and logs the read ---
  def test_fetch
    resp = @stub.fetch(V1::FetchRequest.new(namespace: 'ci', job: 'lint', task: 'golangci', path: 'ci/registry'))

    assert_equal({ 'username' => 'ci-bot', 'token' => 'demo-registry-token' }, resp.values.to_h)
    assert_match %r{fetch ci/lint/golangci read ci/registry}, @log.string
  end

  # --- a namespace with no secret at the path is refused ---
  def test_fetch_refused
    error = assert_raises(GRPC::PermissionDenied) do
      @stub.fetch(V1::FetchRequest.new(namespace: 'default', path: 'ci/registry'))
    end

    assert_match 'default may not read ci/registry', error.details
  end

  # --- mutate answers with a JSON patch and a warning per change, and logs them ---
  def test_mutate
    resp = @stub.mutate(request(UNRULY))

    assert_equal [
      { 'op' => 'replace', 'path' => '/task/0/config/image',
        'value' => 'registry.internal:5000/golangci/golangci-lint:latest' },
      { 'op' => 'add', 'path' => '/task/0/timeout', 'value' => '30m' },
    ], JSON.parse(resp.patch)
    assert_equal 2, resp.warnings.size
    assert_match %r{register ci/lint by ci-runner changed: task golangci pulls}, @log.string
  end

  # --- a job with nothing to change gets an empty patch ---
  def test_mutate_unchanged
    resp = @stub.mutate(request(UNRULY.merge('type' => 'service', 'task' => [{ 'name' => 'web' }])))

    assert_empty resp.patch
    assert_empty resp.warnings.to_a
  end

  # --- validate answers with every violation, and logs their codes ---
  def test_validate
    resp = @stub.validate(request(UNRULY))

    assert_equal %w(source-repository image-unpinned), resp.violations.map(&:code)
    assert_match %r{someone/else\.git}, resp.violations.first.message
    assert_match %r{register ci/lint by ci-runner refused: source-repository, image-unpinned}, @log.string
  end

  # --- a job within the policy gets no violations ---
  def test_validate_allowed
    task = UNRULY['task'][0].merge('config' => { 'image' => 'golangci/golangci-lint:v2.1' }).except('source')

    assert_empty @stub.validate(request(UNRULY.merge('task' => [task]))).violations.to_a
  end
end
