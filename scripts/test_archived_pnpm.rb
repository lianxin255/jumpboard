require 'json'
require 'open3'
require 'yaml'

def git(*args)
  output, status = Open3.capture2('git', *args, chdir: File.expand_path('..', __dir__))
  raise "git #{args.join(' ')} failed" unless status.success?
  output
end

def verify_version_sources(revision, pinned:, explicit:)
  manifest = JSON.parse(git('show', "#{revision}:package.json"))
  expected_pin = pinned ? 'pnpm@11.7.0' : nil
  raise "#{revision}: unexpected packageManager" unless manifest['packageManager'] == expected_pin
  jobs = YAML.safe_load(git('show', "#{revision}:.github/workflows/unit-test.yml")).fetch('jobs')
  tested = []
  jobs.each do |name, job|
    setup = job.fetch('steps').select { |step| step.fetch('uses', '').start_with?('pnpm/action-setup@') }
    raise "#{revision}/#{name}: expected one setup step" unless setup.size == 1
    version = setup.first.dig('with', 'version')
    raise "#{revision}/#{name}: unexpected version #{version.inspect}" unless version == explicit
    tested.concat(job.fetch('strategy').fetch('matrix').fetch('os').map { |os| [name, os] })
  end
  expected = %w[test e2e-test].product(%w[macos-latest windows-latest])
  raise "#{revision}: job matrix changed" unless tested.sort == expected.sort
end

verify_version_sources('9464288^', pinned: false, explicit: 11)
verify_version_sources('9464288', pinned: true, explicit: 11)
verify_version_sources('5542ab7^', pinned: true, explicit: 11)
revisions = git('rev-list', '--ancestry-path', '5542ab7^..0b9fbf3^').lines.map(&:strip)
raise 'missing first fixed revision' unless revisions.include?(git('rev-parse', '5542ab7').strip)
revisions.each { |revision| verify_version_sources(revision, pinned: true, explicit: nil) }
puts "#{revisions.size} historical revisions, four matrix jobs each used the root pnpm pin"
