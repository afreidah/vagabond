#!/usr/bin/env ruby
# frozen_string_literal: true

# -------------------------------------------------------------------------------
# Guardrails - a Vagabond job plugin that keeps jobs to a namespace's policy
#
# Author: Alex Freidah
#
# Answers vagabond server's Describe, Mutate and Validate calls with what
# policy.rb decides from guardrails.yml: Docker Hub images pulled through a
# mirror and default task timeouts as changes; checkouts from foreign
# repositories, credentials in a job, unpinned images and private networks as
# refusals. Fetch answers with the secrets each namespace may read. Run with
# bundle exec ruby guardrails.rb; --help lists its flags.
# -------------------------------------------------------------------------------

$LOAD_PATH.unshift(File.join(__dir__, 'lib'))

require 'grpc'
require 'json'
require 'logger'
require 'optparse'

require 'jobplugin/v1/jobplugin_services_pb'
require_relative 'policy'

module Guardrails
  VERSION = '1.0.0'

  # --- the generated protocol classes ---
  V1 = Vagabond::Jobplugin::V1

  # -------------------------------------------------------------------------
  # Plugin  --  Answers the server's calls with the policy's verdicts
  # -------------------------------------------------------------------------

  class Plugin < V1::JobPlugin::Service
    # --- a plugin judging by policy and logging what it decided to logger ---
    def initialize(policy, logger)
      super()
      @policy = policy
      @logger = logger
    end

    # --- every hook, for every operation, so no operations are listed ---
    def describe(_request, _call)
      V1::DescribeResponse.new(name: 'guardrails', version: VERSION, hooks: %i(HOOK_MUTATE HOOK_VALIDATE HOOK_FETCH))
    end

    # --- the policy's changes as one patch, with a note on each for the submitter ---
    def mutate(request, _call)
      job = JSON.parse(request.job)
      changes = @policy.changes(request.namespace, job)
      return V1::MutateResponse.new if changes.empty?

      log(request, job, "changed: #{changes.map(&:note).join('; ')}")
      V1::MutateResponse.new(patch: JSON.generate(changes.map(&:op)).b, warnings: changes.map(&:note))
    end

    # --- every violation the policy finds, none to allow the job ---
    def validate(request, _call)
      job = JSON.parse(request.job)
      violations = @policy.violations(request.namespace, job)
      log(request, job, "refused: #{violations.map(&:code).uniq.join(', ')}") unless violations.empty?

      V1::ValidateResponse.new(violations: violations.map { |v| V1::Violation.new(code: v.code, message: v.message) })
    end

    # --- the secret at the request's path, refused when its namespace may not read one there ---
    def fetch(request, _call)
      values = @policy.secret(request.namespace, request.path)
      raise GRPC::PermissionDenied, "#{request.namespace} may not read #{request.path}" if values.nil?

      @logger.info("fetch #{request.namespace}/#{request.job}/#{request.task} read #{request.path}")
      V1::FetchResponse.new(values: values)
    end

    private

    # --- one line naming the operation, the job and who submitted it ---
    def log(request, job, what)
      operation = request.operation.to_s.delete_prefix('OPERATION_').downcase
      who = request.caller.empty? ? 'anyone' : request.caller

      @logger.info("#{operation} #{request.namespace}/#{job['name']} by #{who} #{what}")
    end
  end

  # -------------------------------------------------------------------------
  # Command line  --  Where to listen, which policy, and TLS beyond loopback
  # -------------------------------------------------------------------------

  # --- the flags in argv, with the defaults for the rest ---
  def self.options(argv)
    opts = { listen: '127.0.0.1:9000', policy: File.join(__dir__, 'guardrails.yml') }

    OptionParser.new do |o|
      o.banner = 'Usage: guardrails.rb [options]'
      o.on('--listen ADDR', 'host:port to serve on (127.0.0.1:9000)')
      o.on('--policy PATH', 'policy file (guardrails.yml beside this file)')
      o.on('--tls-cert PATH', 'certificate to present to vagabond server')
      o.on('--tls-key PATH', 'key for --tls-cert')
      o.on('--tls-ca PATH', "CA the server's client certificate must chain to")
    end.parse!(argv, into: opts)

    opts
  end

  # --- mutual TLS from the three files, or plain text without any of them ---
  def self.credentials(opts)
    files = opts.values_at(:'tls-cert', :'tls-key', :'tls-ca')
    return :this_port_is_insecure if files.none?

    abort('guardrails: --tls-cert, --tls-key and --tls-ca go together') unless files.all?

    cert, key, ca = files.map { |path| File.read(path) }
    GRPC::Core::ServerCredentials.new(ca, [{ private_key: key, cert_chain: cert }], true)
  end

  # --- serves the plugin until INT or TERM ---
  def self.run(argv)
    opts = options(argv)

    # --- unbuffered, so each line lands when written under a supervisor ---
    $stdout.sync = true
    logger = Logger.new($stdout, progname: 'guardrails')

    server = GRPC::RpcServer.new
    server.add_http2_port(opts[:listen], credentials(opts))
    server.handle(Plugin.new(Policy.load(opts[:policy]), logger))

    logger.info("listening on #{opts[:listen]} with policy #{opts[:policy]}")
    server.run_till_terminated_or_interrupted(%w(INT TERM))
  end
end

Guardrails.run(ARGV) if $PROGRAM_NAME == __FILE__
