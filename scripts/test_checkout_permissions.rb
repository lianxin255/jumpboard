# Inspect only jobs that rely on GITHUB_TOKEN to check out their own repository.
require 'open3'
require 'yaml'

def inspect_workflow(text)
  workflow = YAML.safe_load(text)
  workflow.fetch('jobs').each_with_object({}) do |(name, job), results|
    checkout = job.fetch('steps', []).any? do |step|
      step.fetch('uses', '').start_with?('actions/checkout@') &&
        (step.fetch('with', {}).keys & %w[repository token ssh-key]).empty?
    end
    next unless checkout
    permissions = job.fetch('permissions') { workflow.fetch('permissions') }
    results[name] = case permissions
                    when Hash then %w[read write].include?(permissions['contents'])
                    else %w[read-all write-all].include?(permissions)
                    end
  end
end

def verify(source, text, expected)
  jobs = inspect_workflow(text)
  raise "#{source}: missing matching jobs or unexpected permissions #{jobs}" if jobs.empty? || jobs.value?(!expected)
  puts "#{source}: #{jobs.inspect}"
end

%w[9b3c710^ 9b3c710].each do |revision|
  file, status = Open3.capture2('git', 'show', "#{revision}:.github/workflows/unit-test.yml")
  raise "Unable to read #{revision}" unless status.success?
  verify(revision, file, revision == '9b3c710')
end
%w[ci release].each do |name|
  file = File.join(__dir__, "../.github/workflows/#{name}.yml")
  verify(name, File.read(file), true)
end
