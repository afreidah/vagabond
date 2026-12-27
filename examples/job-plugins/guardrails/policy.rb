# frozen_string_literal: true

# -------------------------------------------------------------------------------
# Guardrails Policy - what the guardrails job plugin changes and refuses
#
# Author: Alex Freidah
#
# Judges one job's JSON form, as vagabond job validate -json prints it, against
# the policy file. Changes are RFC 6902 patch operations, each with a note for
# the submitter; refusals are a stable code and a message. It also holds the
# secrets each namespace may fetch. No gRPC here, so the rules test on their
# own.
# -------------------------------------------------------------------------------

require 'yaml'

module Guardrails
  # --- one change: a JSON patch operation and the note shown for it ---
  Change = Struct.new(:op, :note)

  # --- one reason to refuse a job: a stable code and a message ---
  Violation = Struct.new(:code, :message)

  # --- shapes of credentials that never belong in a job file ---
  CREDENTIALS = {
    'an AWS access key' => /\b(AKIA|ASIA)[0-9A-Z]{16}\b/,
    'a GitHub token' => /\b(gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})\b/,
    'a GitLab token' => /\bglpat-[A-Za-z0-9_-]{20,}/,
    'a private key' => /-----BEGIN [A-Z ]*PRIVATE KEY-----/,
  }.freeze

  # --- registries that are Docker Hub under another name ---
  DOCKER_HUB = %w(docker.io index.docker.io registry-1.docker.io).freeze

  # -------------------------------------------------------------------------
  # Policy  --  The mirror for every job, and each namespace's own rules
  # -------------------------------------------------------------------------

  class Policy
    # --- the policy in the YAML file at path ---
    def self.load(path)
      new(YAML.safe_load_file(path))
    end

    # --- the policy settings describe, as the YAML file holds them ---
    def initialize(settings)
      @mirror = settings['mirror']
      @namespaces = settings.fetch('namespaces', nil) || {}
    end

    # --- every change job in namespace gets, in task order ---
    def changes(namespace, job)
      timeout = job['type'] == 'service' ? nil : rules(namespace)['timeout']

      tasks(job).flat_map do |task, index|
        [mirrored(task, index), timed(task, index, timeout)].compact
      end
    end

    # --- every reason job in namespace is refused, none to allow it ---
    def violations(namespace, job)
      rules = rules(namespace)
      secrets = secret_values(job)

      tasks(job).flat_map do |task, _|
        [
          repository(task, rules['repositories']),
          *credentials(task, secrets),
          unpinned(task),
          private_network(task, namespace, rules['deny_private_network']),
        ].compact
      end
    end

    # --- the values of the secret at path as strings, nil when namespace may not read one there ---
    def secret(namespace, path)
      rules(namespace).fetch('secrets', {})[path]&.transform_values(&:to_s)
    end

    private

    # --- namespace's rules, none for a namespace the file does not list ---
    def rules(namespace)
      @namespaces[namespace] || {}
    end

    # --- each task with its index, the one its patch paths name ---
    def tasks(job)
      job.fetch('task', []).each_with_index
    end

    # -------------------------------------------------------------------------
    # Changes  --  Pull Docker Hub images through the mirror, default timeouts
    # -------------------------------------------------------------------------

    # --- task's Docker Hub image, pulled through the mirror instead ---
    def mirrored(task, index)
      image = task.dig('config', 'image')
      return unless @mirror && image.is_a?(String) && docker_hub?(image)

      path = image.split('/', 2).then { |first, rest| DOCKER_HUB.include?(first) ? rest : image }
      path = "library/#{path}" unless path.include?('/')

      Change.new({ 'op' => 'replace', 'path' => "/task/#{index}/config/image", 'value' => "#{@mirror}/#{path}" },
                 "task #{task['name']} pulls #{image} through #{@mirror}")
    end

    # --- whether image names no registry, or names Docker Hub ---
    def docker_hub?(image)
      first, rest = image.split('/', 2)

      rest.nil? || DOCKER_HUB.include?(first) || !first.match?(/[.:]|\Alocalhost\z/)
    end

    # --- task's timeout, the namespace's default when the task sets none ---
    def timed(task, index, timeout)
      return if timeout.nil? || task.key?('timeout')

      Change.new({ 'op' => 'add', 'path' => "/task/#{index}/timeout", 'value' => timeout },
                 "task #{task['name']} sets no timeout, so it is given #{timeout}")
    end

    # -------------------------------------------------------------------------
    # Violations  --  Repositories, credentials, pinned images, private networks
    # -------------------------------------------------------------------------

    # --- task's checkout, refused from outside the allowed repositories ---
    def repository(task, allowed)
      repo = task.dig('source', 'repository')
      return if allowed.nil? || repo.nil? || allowed.any? { |prefix| repo.start_with?(prefix) }

      Violation.new('source-repository',
                    "Task #{task['name']} checks out #{repo}, which is not under #{allowed.join(' or ')}.")
    end

    # --- each env value and config string of task that holds a credential ---
    def credentials(task, secrets)
      leaves(task.slice('env', 'config')).filter_map do |where, value|
        text = secrets.reduce(value) { |rest, secret| rest.gsub(secret, '') }
        kind, = CREDENTIALS.find { |_, pattern| text.match?(pattern) }
        next unless kind

        Violation.new('secret-in-job', "Task #{task['name']}'s #{where} holds what looks like #{kind}. " \
                                       'Pass it as secret dispatch metadata or render it from Vault.')
      end
    end

    # --- every string in value, with the path it sits at ---
    def leaves(value, path = nil)
      case value
      when Hash then value.flat_map { |key, item| leaves(item, [path, key].compact.join('.')) }
      when Array then value.each_with_index.flat_map { |item, i| leaves(item, "#{path}[#{i}]") }
      when String then [[path, value]]
      else []
      end
    end

    # --- the values of the job's secret metadata, which are meant to be there ---
    def secret_values(job)
      declared = job.dig('parameterized', 'meta') || []

      declared.select { |key| key['secret'] }.filter_map { |key| job.dig('meta', key['name']) }.reject(&:empty?)
    end

    # --- task's image, refused when it names no tag or latest ---
    def unpinned(task)
      image = task.dig('config', 'image')
      return if !image.is_a?(String) || image.include?('@sha256:')

      tag = image.split('/').last.split(':', 2)[1]
      return if tag && tag != 'latest'

      Violation.new('image-unpinned', "Task #{task['name']} runs #{image}, which changes whenever it is pushed. " \
                                      'Name a version tag or a digest.')
    end

    # --- task asking for private networks where namespace forbids them ---
    def private_network(task, namespace, denied)
      return unless denied && task.dig('network', 'private')

      Violation.new('private-network', "Task #{task['name']} asks for private networks, " \
                                       "which jobs in #{namespace} may not reach.")
    end
  end
end
